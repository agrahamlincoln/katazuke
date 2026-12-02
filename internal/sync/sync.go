// Package sync implements repository synchronization logic for keeping
// local git repositories up to date with their remotes.
package sync

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/agrahamlincoln/katazuke/internal/parallel"
	// Imported under another name: GitOps parameters are named git.
	gitpkg "github.com/agrahamlincoln/katazuke/pkg/git"
)

// Status represents the outcome of syncing a single repository.
type Status int

const (
	// Synced indicates the repository was successfully updated.
	Synced Status = iota
	// Skipped indicates the repository was intentionally skipped.
	Skipped
	// Failed indicates an error occurred while syncing.
	Failed
	// Switched indicates the repo was on a merged branch and switched to default.
	Switched
	// UpToDate indicates the repository was already current with the remote.
	UpToDate
)

// String returns the human-readable name of a Status value.
func (s Status) String() string {
	switch s {
	case Synced:
		return "Synced"
	case Skipped:
		return "Skipped"
	case Failed:
		return "Failed"
	case Switched:
		return "Switched"
	case UpToDate:
		return "UpToDate"
	default:
		return fmt.Sprintf("Status(%d)", int(s))
	}
}

// Result represents the outcome of syncing a single repository.
type Result struct {
	RepoPath      string
	RepoName      string
	Status        Status
	Message       string
	CommitsPulled int // number of commits pulled, populated when known
}

// Options controls sync behavior.
type Options struct {
	Strategy           string // "rebase", "merge", "ff-only"
	SkipDirty          bool
	AutoStash          bool
	DryRun             bool
	SwitchMergedBranch bool
}

// GitOps defines the git operations needed by the sync logic.
// This interface enables testing with mocks.
type GitOps interface {
	Fetch(repoPath, remote string) error
	IsClean(repoPath string) (bool, error)
	CurrentBranch(repoPath string) (string, error)
	DefaultBranch(repoPath string) (string, error)
	HasRemote(repoPath, remote string) bool
	Pull(repoPath string, strategy string) error
	IsMerged(repoPath, branch, base string) (bool, error)
	Checkout(repoPath, branch string) error
	MergeBase(repoPath string, ref1, ref2 string) (string, error)
	MergeTree(repoPath string, base, local, remote string) (string, bool, error)
	StashPush(repoPath string, message string) (bool, error)
	StashPop(repoPath string) error
	StashCreate(repoPath string) (string, error)
	WouldConflict(repoPath, ours, theirs string) (bool, error)
	ResetMerge(repoPath string) error
	Worktrees(repoPath string) ([]gitpkg.Worktree, error)
	PruneWorktrees(repoPath string) error
	RebaseAbort(repoPath string) error
	MergeAbort(repoPath string) error
	RevListCount(repoPath, spec string) (int, error)
}

// ResultFunc is called sequentially as each repo finishes syncing.
// completed is the number of repos finished so far; total is the
// total number of repos being synced.
type ResultFunc func(completed, total int, result Result)

// All syncs all provided repository paths using the given number of
// workers and returns results. An optional callback is called
// sequentially as each repo completes.
func All(repos []string, opts Options, git GitOps, workers int, onResult ResultFunc) []Result {
	return parallel.Run(repos, workers, func(repoPath string) Result {
		return syncOne(repoPath, opts, git)
	}, func(completed, total int, result Result) {
		if onResult != nil {
			onResult(completed, total, result)
		}
	})
}

func syncOne(repoPath string, opts Options, git GitOps) Result {
	repoName := filepath.Base(repoPath)
	result := Result{
		RepoPath: repoPath,
		RepoName: repoName,
	}

	// Check for origin remote.
	if !git.HasRemote(repoPath, "origin") {
		result.Status = Skipped
		result.Message = "no origin remote"
		return result
	}

	// Always fetch first (safe operation).
	slog.Debug("fetching", "repo", repoName)
	if err := git.Fetch(repoPath, "origin"); err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("fetch failed: %v", err)
		return result
	}

	// Determine the default branch.
	defaultBranch, err := git.DefaultBranch(repoPath)
	if err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("could not determine default branch: %v", err)
		return result
	}

	// Check if we're on the default branch.
	currentBranch, err := git.CurrentBranch(repoPath)
	if err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("could not determine current branch: %v", err)
		return result
	}

	if currentBranch != defaultBranch {
		if r, handled := syncDefaultElsewhere(repoPath, repoName, defaultBranch, opts, git); handled {
			return r
		}
	}

	if currentBranch == "" {
		return syncDetachedHEAD(repoPath, repoName, defaultBranch, opts, git)
	}

	if currentBranch != defaultBranch {
		return syncNonDefault(repoPath, repoName, currentBranch, defaultBranch, opts, git)
	}

	// Check working tree status.
	clean, err := git.IsClean(repoPath)
	if err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("could not check working tree: %v", err)
		return result
	}

	if clean {
		return syncClean(repoPath, repoName, defaultBranch, opts, git)
	}
	return syncDirty(repoPath, repoName, defaultBranch, opts, git)
}

// syncDefaultElsewhere handles a default branch checked out in a linked
// worktree, which stops the main checkout from switching to it. The
// branch is updated in that worktree instead, if nobody is using it. A
// worktree whose directory is gone is pruned so the usual path can run.
// handled is false when the usual path should run.
func syncDefaultElsewhere(repoPath, repoName, defaultBranch string, opts Options, git GitOps) (result Result, handled bool) {
	worktrees, err := git.Worktrees(repoPath)
	if err != nil {
		slog.Debug("could not list worktrees", "repo", repoName, "error", err)
		return Result{}, false
	}
	idx := slices.IndexFunc(worktrees, func(w gitpkg.Worktree) bool {
		return !w.Main && w.Branch == defaultBranch
	})
	if idx < 0 {
		return Result{}, false
	}
	wt := worktrees[idx]
	if wt.Prunable {
		if !opts.DryRun {
			if pruneErr := git.PruneWorktrees(repoPath); pruneErr != nil {
				slog.Debug("could not prune worktrees", "repo", repoName, "error", pruneErr)
			}
		}
		return Result{}, false
	}

	where := displayPath(repoPath, wt.Path)
	result = Result{RepoPath: repoPath, RepoName: repoName, Status: Skipped}
	if wt.Locked {
		result.Message = fmt.Sprintf("%s is checked out in locked worktree %s; left as-is", defaultBranch, where)
		return result, true
	}
	clean, err := git.IsClean(wt.Path)
	if err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("could not check worktree %s: %v", where, err)
		return result, true
	}
	if !clean {
		result.Message = fmt.Sprintf("%s is checked out in worktree %s, which has uncommitted changes", defaultBranch, where)
		return result, true
	}

	result = syncClean(wt.Path, repoName, defaultBranch, opts, git)
	result.RepoPath = repoPath
	switch {
	case result.Status == Skipped && opts.DryRun:
		result.Message = strings.TrimSuffix(result.Message, " (dry run)") + ", in worktree " + where + " (dry run)"
	case result.Message != "":
		result.Message += " in worktree " + where
	}
	return result, true
}

// displayPath shows path relative to the repository when it lies inside it.
func displayPath(repoPath, path string) string {
	rel, err := filepath.Rel(repoPath, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return path
	}
	return rel
}

func syncDetachedHEAD(repoPath, repoName, defaultBranch string, opts Options, git GitOps) Result {
	result := Result{
		RepoPath: repoPath,
		RepoName: repoName,
	}

	clean, err := git.IsClean(repoPath)
	if err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("could not check working tree: %v", err)
		return result
	}

	if !clean {
		result.Status = Skipped
		result.Message = "detached HEAD with dirty working tree"
		return result
	}

	if opts.DryRun {
		result.Status = Skipped
		result.Message = fmt.Sprintf("would switch from detached HEAD to %s and sync (dry run)", defaultBranch)
		return result
	}

	slog.Debug("switching from detached HEAD", "repo", repoName, "to", defaultBranch)
	if err := git.Checkout(repoPath, defaultBranch); err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("could not switch to %s: %v", defaultBranch, err)
		return result
	}

	pullResult := syncClean(repoPath, repoName, defaultBranch, opts, git)
	if pullResult.Status == Failed {
		return pullResult
	}

	result.Status = Switched
	if pullResult.Status == UpToDate {
		result.Message = fmt.Sprintf("switched from detached HEAD to %s (up-to-date)", defaultBranch)
	} else {
		msg := fmt.Sprintf("switched from detached HEAD to %s and synced", defaultBranch)
		if pullResult.CommitsPulled > 0 {
			msg += fmt.Sprintf(" (%d %s)", pullResult.CommitsPulled, pluralCommit(pullResult.CommitsPulled))
		}
		result.Message = msg
	}
	return result
}

func syncNonDefault(repoPath, repoName, currentBranch, defaultBranch string, opts Options, git GitOps) Result {
	result := Result{
		RepoPath: repoPath,
		RepoName: repoName,
	}

	// Check if the current branch is merged into origin/<default>.
	remoteDefault := "origin/" + defaultBranch
	merged, err := git.IsMerged(repoPath, currentBranch, remoteDefault)
	if err != nil {
		// If we can't determine merge status, fall back to the original skip behavior.
		slog.Debug("could not check merge status", "repo", repoName, "error", err)
		result.Status = Skipped
		result.Message = fmt.Sprintf("on branch %q, not default branch %q", currentBranch, defaultBranch)
		return result
	}

	if !merged {
		result.Status = Skipped
		result.Message = fmt.Sprintf("on branch %q, not default branch %q", currentBranch, defaultBranch)
		return result
	}

	if !opts.SwitchMergedBranch {
		result.Status = Skipped
		result.Message = fmt.Sprintf("on branch %q (merged into %s, safe to switch)", currentBranch, defaultBranch)
		return result
	}

	// Only switch if working tree is clean.
	clean, err := git.IsClean(repoPath)
	if err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("could not check working tree: %v", err)
		return result
	}

	if !clean {
		result.Status = Skipped
		result.Message = fmt.Sprintf("on branch %q (merged, but working tree is dirty)", currentBranch)
		return result
	}

	if opts.DryRun {
		result.Status = Skipped
		result.Message = fmt.Sprintf("would switch from merged branch %q to %s (dry run)", currentBranch, defaultBranch)
		return result
	}

	slog.Debug("switching from merged branch", "repo", repoName, "from", currentBranch, "to", defaultBranch)
	if err := git.Checkout(repoPath, defaultBranch); err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("could not switch to %s: %v", defaultBranch, err)
		return result
	}

	// Now continue with normal sync (clean working tree on default branch).
	pullResult := syncClean(repoPath, repoName, defaultBranch, opts, git)
	if pullResult.Status == Failed {
		return pullResult
	}

	result.Status = Switched
	if pullResult.Status == UpToDate {
		result.Message = fmt.Sprintf("switched from merged branch %q to %s (up-to-date)", currentBranch, defaultBranch)
	} else {
		msg := fmt.Sprintf("switched from merged branch %q to %s and synced", currentBranch, defaultBranch)
		if pullResult.CommitsPulled > 0 {
			msg += fmt.Sprintf(" (%d %s)", pullResult.CommitsPulled, pluralCommit(pullResult.CommitsPulled))
		}
		result.Message = msg
	}
	return result
}

func syncClean(repoPath, repoName, defaultBranch string, opts Options, git GitOps) Result {
	result := Result{
		RepoPath: repoPath,
		RepoName: repoName,
	}

	// Check how many commits we're behind the remote. This uses the
	// already-fetched origin ref, so the count matches what pull will apply.
	remoteRef := "origin/" + defaultBranch
	behindCount, countErr := git.RevListCount(repoPath, "HEAD.."+remoteRef)
	if countErr == nil && behindCount == 0 {
		result.Status = UpToDate
		return result
	}

	if opts.DryRun {
		result.Status = Skipped
		if countErr == nil {
			result.Message = fmt.Sprintf("would pull, %d %s behind (dry run)", behindCount, pluralCommit(behindCount))
		} else {
			result.Message = "would pull (dry run)"
		}
		return result
	}

	slog.Debug("pulling", "repo", repoName, "strategy", opts.Strategy)
	if err := git.Pull(repoPath, opts.Strategy); err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("pull failed: %v", err)
		return result
	}

	result.Status = Synced
	if countErr == nil {
		result.CommitsPulled = behindCount
		result.Message = fmt.Sprintf("%d %s", behindCount, pluralCommit(behindCount))
	} else {
		result.Message = "pulled successfully"
	}
	return result
}

func syncDirty(repoPath, repoName, defaultBranch string, opts Options, git GitOps) Result {
	result := Result{
		RepoPath: repoPath,
		RepoName: repoName,
	}

	if opts.SkipDirty {
		result.Status = Skipped
		result.Message = "dirty working tree (skip_dirty enabled)"
		return result
	}

	if !opts.AutoStash {
		result.Status = Skipped
		result.Message = "dirty working tree (auto_stash disabled)"
		return result
	}

	// Simulate the merge with merge-tree to check for conflicts.
	remoteRef := "origin/" + defaultBranch
	base, err := git.MergeBase(repoPath, "HEAD", remoteRef)
	if err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("merge-base failed: %v", err)
		return result
	}

	_, hasConflicts, err := git.MergeTree(repoPath, base, "HEAD", remoteRef)
	if err != nil {
		result.Status = Failed
		result.Message = fmt.Sprintf("merge-tree simulation failed: %v", err)
		return result
	}

	if hasConflicts {
		result.Status = Skipped
		result.Message = "dirty working tree with potential merge conflicts"
		return result
	}

	// Check how many commits we're behind the remote. This uses the
	// already-fetched origin ref, so the count matches what pull will apply.
	behindCount, countErr := git.RevListCount(repoPath, "HEAD.."+remoteRef)
	if countErr == nil && behindCount == 0 {
		result.Status = UpToDate
		return result
	}

	incoming := "incoming commits"
	if countErr == nil {
		incoming = fmt.Sprintf("%d incoming %s", behindCount, pluralCommit(behindCount))
	}
	if status, msg, ok := checkLocalChanges(repoPath, remoteRef, incoming, git); !ok {
		result.Status = status
		result.Message = msg
		return result
	}

	if opts.DryRun {
		result.Status = Skipped
		if countErr == nil {
			result.Message = fmt.Sprintf("would stash, pull, and pop, %d %s behind (dry run)", behindCount, pluralCommit(behindCount))
		} else {
			result.Message = "would stash, pull, and pop (dry run)"
		}
		return result
	}

	if msg, ok := stashPullPop(repoPath, repoName, incoming, opts, git); !ok {
		result.Status = Failed
		result.Message = msg
		return result
	}

	result.Status = Synced
	if countErr == nil {
		result.CommitsPulled = behindCount
		result.Message = fmt.Sprintf("%d %s, auto-stash", behindCount, pluralCommit(behindCount))
	} else {
		result.Message = "pulled with auto-stash"
	}
	return result
}

// checkLocalChanges tests whether the uncommitted changes would conflict
// with the incoming commits once stashed and popped. It works on a stash
// commit that is never added to the stash list, so the repo is untouched.
// When ok is false the repo must be left as it is, with status and msg
// saying why.
func checkLocalChanges(repoPath, remoteRef, incoming string, git GitOps) (status Status, msg string, ok bool) {
	stashCommit, err := git.StashCreate(repoPath)
	if err != nil {
		return Failed, fmt.Sprintf("could not snapshot local changes: %v", err), false
	}
	if stashCommit == "" {
		// Only untracked files: stash push will not touch them either.
		return 0, "", true
	}
	conflict, err := git.WouldConflict(repoPath, remoteRef, stashCommit)
	if err != nil {
		return Failed, fmt.Sprintf("could not check local changes against %s: %v", remoteRef, err), false
	}
	if conflict {
		return Skipped, fmt.Sprintf("local changes conflict with %s; left as-is", incoming), false
	}
	return 0, "", true
}

// stashPullPop stashes local changes, pulls, and re-applies them. Whatever
// fails, it leaves no unmerged files behind and the user's changes either
// in the working tree or in the stash, and the message says which.
func stashPullPop(repoPath, repoName, incoming string, opts Options, git GitOps) (msg string, ok bool) {
	stashed, err := git.StashPush(repoPath, "katazuke: auto-stash before sync")
	if err != nil {
		return fmt.Sprintf("stash push failed: %v", err), false
	}
	slog.Debug("stash push completed", "repo", repoName, "created", stashed)

	slog.Debug("pulling with stash", "repo", repoName, "strategy", opts.Strategy)
	if err := git.Pull(repoPath, opts.Strategy); err != nil {
		// Pull failed -- abort the partial pull to restore pre-pull state,
		// then put the local changes back where the user left them.
		slog.Debug("aborting partial pull", "repo", repoName, "strategy", opts.Strategy)
		abortPull(repoPath, opts.Strategy, git)
		if stashed {
			if popMsg := popStash(repoPath, git); popMsg != "" {
				return fmt.Sprintf("pull failed (aborted): %v; %s", err, popMsg), false
			}
		}
		return fmt.Sprintf("pull failed (aborted, local changes restored): %v", err), false
	}

	if stashed {
		slog.Debug("popping stash", "repo", repoName)
		if popMsg := popStash(repoPath, git); popMsg != "" {
			return fmt.Sprintf("pulled %s, but %s", incoming, popMsg), false
		}
	}
	return "", true
}

// popStash re-applies the auto-stash. If that conflicts, it resets the
// conflicted files so the repo has no unmerged entries, which leaves the
// changes in the stash. It returns "" on success, otherwise a message
// saying where the user's changes are.
func popStash(repoPath string, git GitOps) string {
	popErr := git.StashPop(repoPath)
	if popErr == nil {
		return ""
	}
	if err := git.ResetMerge(repoPath); err != nil {
		return fmt.Sprintf("stash pop failed (%v) and cleanup failed (%v); "+
			"local changes are in the stash, resolve manually", popErr, err)
	}
	return "local changes conflict with them and are kept in the stash " +
		"(run git stash pop to resolve)"
}

func pluralCommit(n int) string {
	if n == 1 {
		return "commit"
	}
	return "commits"
}

// abortPull attempts to abort a partial pull by running the appropriate
// abort command based on the strategy used. Errors are logged but not
// returned since this is a best-effort cleanup.
func abortPull(repoPath, strategy string, git GitOps) {
	switch strategy {
	case "rebase":
		if err := git.RebaseAbort(repoPath); err != nil {
			slog.Debug("rebase --abort failed (may not be in rebase state)", "error", err)
		}
	default:
		if err := git.MergeAbort(repoPath); err != nil {
			slog.Debug("merge --abort failed (may not be in merge state)", "error", err)
		}
	}
}
