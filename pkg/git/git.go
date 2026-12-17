// Package git provides functions for interacting with git repositories
// by shelling out to the git CLI.
package git

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// command builds a git command run in dir. Git must never wait on the
// terminal for credentials: katazuke runs it across many repos in
// parallel, so a prompt would stall the run behind a progress line.
func command(dir string, args ...string) *exec.Cmd {
	// #nosec G204 - all git args are controlled by internal callers
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd
}

// Error is a failed git command. Its message is a single line, the command
// and git's reason, because it is shown among many per-repo results. Stderr
// keeps everything git printed.
type Error struct {
	Args   []string
	Err    error
	Stderr string
}

func (e *Error) Error() string {
	cmd := "git " + strings.Join(e.Args, " ")
	if reason := gitReason(e.Stderr); reason != "" {
		return cmd + ": " + reason
	}
	return cmd + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// gitReason picks the line of git's stderr that says why it failed: the
// first fatal: or error: line, else the first line that is not progress,
// remote chatter, or advice. When that line introduces a list, such as the
// files a merge would overwrite, the first few items are appended.
func gitReason(stderr string) string {
	lines := strings.Split(stderr, "\n")
	pick := -1
	reason := ""
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if r, ok := cutErrorPrefix(line); ok {
			pick, reason = i, r
			break
		}
		if pick < 0 && line != "" && !isGitChatter(line) {
			pick, reason = i, line
		}
	}
	if pick < 0 || !strings.HasSuffix(reason, ":") {
		return reason
	}
	var items []string
	for _, raw := range lines[pick+1:] {
		if !strings.HasPrefix(raw, "\t") {
			break
		}
		items = append(items, strings.TrimSpace(raw))
	}
	return reason + " " + summarizeList(items, 3)
}

func cutErrorPrefix(line string) (string, bool) {
	for _, prefix := range []string{"fatal: ", "error: "} {
		if reason, ok := strings.CutPrefix(line, prefix); ok {
			return reason, true
		}
	}
	return "", false
}

// summarizeList joins up to limit items and counts the rest.
func summarizeList(items []string, limit int) string {
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:limit], ", "), len(items)-limit)
}

func isGitChatter(line string) bool {
	for _, prefix := range []string{"From ", "To ", "remote:", "hint:", "* ", "+ ", "- ", "= ", "!", "->"} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	// Ref update lines such as "30ba47c..bb7c893  main -> origin/main".
	return strings.Contains(line, " -> ")
}

// run executes git in repoPath and returns its trimmed stdout. A failure
// is returned as an *Error.
func run(repoPath string, args ...string) (string, error) {
	out, err := command(repoPath, args...).Output()
	if err != nil {
		gitErr := &Error{Args: args, Err: err}
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			gitErr.Stderr = string(exitErr.Stderr)
		}
		slog.Debug("git command failed", "args", args, "error", err, "stderr", gitErr.Stderr)
		return "", gitErr
	}
	return strings.TrimSpace(string(out)), nil
}

// TopLevel returns the absolute path of the top-level directory of the git
// repository containing the given path. Returns an error if the path is not
// inside a git repository.
func TopLevel(path string) (string, error) {
	return run(path, "rev-parse", "--show-toplevel")
}

// IsRepo returns true if the given path is inside a git repository.
func IsRepo(path string) bool {
	return command("", "-C", path, "rev-parse", "--git-dir").Run() == nil
}

// CurrentBranch returns the name of the currently checked-out branch.
func CurrentBranch(repoPath string) (string, error) {
	return run(repoPath, "branch", "--show-current")
}

// DefaultBranch returns the default branch name (main or master) by checking
// what the origin HEAD points to, falling back to a local heuristic.
func DefaultBranch(repoPath string) (string, error) {
	// Try the remote HEAD symref first.
	out, err := run(repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "--short")
	if err == nil {
		// Output is like "origin/main" -- strip the remote prefix.
		if _, branch, found := strings.Cut(out, "/"); found {
			return branch, nil
		}
		return out, nil
	}

	// Fallback: check if "main" or "master" exists locally.
	branches, err := ListBranches(repoPath)
	if err != nil {
		return "", err
	}
	if slices.Contains(branches, "main") {
		return "main", nil
	}
	if slices.Contains(branches, "master") {
		return "master", nil
	}
	return "", fmt.Errorf("could not determine default branch for %s", repoPath)
}

// ListBranches returns all local branch names.
func ListBranches(repoPath string) ([]string, error) {
	out, err := run(repoPath, "branch", "--format=%(refname:short)")
	if err != nil {
		return nil, err
	}
	return filterBranches(splitNonEmpty(out)), nil
}

// MergedBranches returns local branches that have been merged into the given base branch.
func MergedBranches(repoPath, base string) ([]string, error) {
	out, err := run(repoPath, "branch", "--merged", base, "--format=%(refname:short)")
	if err != nil {
		return nil, err
	}
	return filterBranches(splitNonEmpty(out)), nil
}

// filterBranches removes pseudo-branch entries from git branch output.
// When HEAD is detached, git includes a "(HEAD detached at ...)" entry in
// branch listings even with --format=%(refname:short). These are not real
// branch names and must be excluded.
func filterBranches(branches []string) []string {
	result := make([]string, 0, len(branches))
	for _, b := range branches {
		if !strings.HasPrefix(b, "(") {
			result = append(result, b)
		}
	}
	return result
}

// IsMerged returns true if the given branch has been merged into base.
func IsMerged(repoPath, branch, base string) (bool, error) {
	merged, err := MergedBranches(repoPath, base)
	if err != nil {
		return false, err
	}
	return slices.Contains(merged, branch), nil
}

// FetchPrune fetches from remote and deletes remote-tracking branches that
// no longer exist there, so they reflect what the remote actually holds.
func FetchPrune(repoPath, remote string) error {
	_, err := run(repoPath, "fetch", "--prune", remote)
	return err
}

// UnpushedWork describes what deleting the repository would lose: commits
// on local branches or HEAD that no remote-tracking branch contains, stash
// entries, and linked worktrees. It returns nil when there is none.
// Remote-tracking branches can be stale, so callers should FetchPrune first.
func UnpushedWork(repoPath string) ([]string, error) {
	var reasons []string

	out, err := run(repoPath, "rev-list", "--count", "HEAD", "--branches", "--not", "--remotes")
	if err != nil {
		return nil, err
	}
	commits, err := strconv.Atoi(out)
	if err != nil {
		return nil, fmt.Errorf("parsing unpushed commit count %q: %w", out, err)
	}
	if commits > 0 {
		reasons = append(reasons, fmt.Sprintf("%d %s not pushed to any remote", commits, plural(commits, "commit", "commits")))
	}

	out, err = run(repoPath, "stash", "list")
	if err != nil {
		return nil, err
	}
	if stashes := len(splitNonEmpty(out)); stashes > 0 {
		reasons = append(reasons, fmt.Sprintf("%d %s", stashes, plural(stashes, "stash entry", "stash entries")))
	}

	worktrees, err := linkedWorktrees(repoPath)
	if err != nil {
		return nil, err
	}
	if worktrees > 0 {
		reasons = append(reasons, fmt.Sprintf("%d linked %s", worktrees, plural(worktrees, "worktree", "worktrees")))
	}
	return reasons, nil
}

// linkedWorktrees counts the repository's linked worktrees whose directory
// still exists. Worktrees git marks prunable have nothing left to lose.
func linkedWorktrees(repoPath string) (int, error) {
	worktrees, err := Worktrees(repoPath)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, wt := range worktrees {
		if !wt.Main && !wt.Prunable {
			count++
		}
	}
	return count, nil
}

// PruneWorktrees removes git's records of worktrees whose directories no
// longer exist. Locked worktrees are kept.
func PruneWorktrees(repoPath string) error {
	_, err := run(repoPath, "worktree", "prune")
	return err
}

// RemoveWorktree deletes a linked worktree. Without force, git refuses
// when the worktree is locked or has uncommitted or untracked files.
func RemoveWorktree(repoPath, path string) error {
	_, err := run(repoPath, "worktree", "remove", path)
	return err
}

// Worktree is one working tree of a repository, as git worktree list
// reports it.
type Worktree struct {
	Path string
	Head string
	// Branch is the checked-out branch's short name, empty when detached.
	Branch string
	// Main is true for the repository's main working tree.
	Main       bool
	Locked     bool
	LockReason string
	// Prunable is true when the worktree's directory no longer exists.
	Prunable bool
}

// Worktrees lists the repository's working trees, main one first.
func Worktrees(repoPath string) ([]Worktree, error) {
	out, err := command(repoPath, "worktree", "list", "--porcelain", "-z").Output()
	if err != nil {
		return nil, &Error{Args: []string{"worktree", "list"}, Err: err}
	}
	var worktrees []Worktree
	var cur *Worktree
	// Each attribute ends in NUL and each worktree ends in an extra NUL.
	for field := range strings.SplitSeq(string(out), "\x00") {
		if field == "" {
			cur = nil
			continue
		}
		key, value, _ := strings.Cut(field, " ")
		if key == "worktree" {
			worktrees = append(worktrees, Worktree{Path: value, Main: len(worktrees) == 0})
			cur = &worktrees[len(worktrees)-1]
			continue
		}
		if cur == nil {
			continue
		}
		switch key {
		case "HEAD":
			cur.Head = value
		case "branch":
			cur.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "locked":
			cur.Locked, cur.LockReason = true, value
		case "prunable":
			cur.Prunable = true
		}
	}
	return worktrees, nil
}

// IsLinkedWorktree reports whether path is a linked worktree of another
// repository rather than a repository's main working tree.
func IsLinkedWorktree(path string) bool {
	out, err := run(path, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return false
	}
	gitDir, commonDir, ok := strings.Cut(out, "\n")
	return ok && gitDir != commonDir
}

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return singular
	}
	return pluralForm
}

// RemoteURL returns the fetch URL of the given remote (usually "origin").
func RemoteURL(repoPath, remote string) (string, error) {
	return run(repoPath, "remote", "get-url", remote)
}

// Fetch fetches from the given remote.
func Fetch(repoPath, remote string) error {
	_, err := run(repoPath, "fetch", remote)
	return err
}

// DeleteLocalBranch deletes a local branch. If force is true, uses -D instead of -d.
func DeleteLocalBranch(repoPath, branch string, force bool) error {
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := run(repoPath, "branch", flag, branch)
	return err
}

// RemoteBranchExists asks the remote itself, not the local remote-tracking
// refs, whether it has the branch.
func RemoteBranchExists(repoPath, remote, branch string) (bool, error) {
	_, err := run(repoPath, "ls-remote", "--exit-code", "--heads", remote, "refs/heads/"+branch)
	if err == nil {
		return true, nil
	}
	// --exit-code makes a missing ref exit 2, apart from other failures.
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == 2 {
		return false, nil
	}
	return false, err
}

// DeleteRemoteBranch deletes a branch on the given remote.
func DeleteRemoteBranch(repoPath, remote, branch string) error {
	_, err := run(repoPath, "push", remote, "--delete", branch)
	return err
}

// IsAncestor reports whether ancestor is reachable from descendant. A
// commit counts as its own ancestor. It returns an error when git cannot
// decide, for example because one of the commits is not present locally.
func IsAncestor(repoPath, ancestor, descendant string) (bool, error) {
	_, err := run(repoPath, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// HasCommit reports whether the commit object exists in the local repository.
func HasCommit(repoPath, sha string) bool {
	_, err := run(repoPath, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// FetchPullHead downloads the head commit of a GitHub pull request from the
// given remote. GitHub keeps refs/pull/<n>/head after the PR's branch is
// deleted, so this reaches commits no branch ref points at.
func FetchPullHead(repoPath, remote string, number int) error {
	_, err := run(repoPath, "fetch", "--quiet", remote, fmt.Sprintf("refs/pull/%d/head", number))
	return err
}

// RevParse returns the full SHA of the given ref.
func RevParse(repoPath, ref string) (string, error) {
	return run(repoPath, "rev-parse", "--verify", ref)
}

// CommitDate returns the committer date of the latest commit on the given
// branch. Rebase, amend and cherry-pick keep the author date but set the
// committer date to now, so it reflects when the branch was last worked on.
func CommitDate(repoPath, branch string) (time.Time, error) {
	out, err := run(repoPath, "log", "-1", "--format=%cI", branch)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, out)
}

// IsClean returns true if the working tree has no uncommitted changes.
// Linked worktrees nested inside the working tree are separate checkouts,
// so git's report of them as untracked directories is ignored.
func IsClean(repoPath string) (bool, error) {
	entries, err := statusEntries(repoPath)
	if err != nil {
		return false, err
	}
	if len(entries) == 0 {
		return true, nil
	}
	var untrackedDirs []string
	for _, e := range entries {
		dir, ok := strings.CutPrefix(e, "?? ")
		if !ok || !strings.HasSuffix(dir, "/") {
			return false, nil
		}
		untrackedDirs = append(untrackedDirs, dir)
	}
	nested, err := nestedWorktrees(repoPath)
	if err != nil || len(nested) == 0 {
		return false, err
	}
	// Collapsed directories can hide other untracked files beside the
	// worktrees; list them in full to tell the two apart.
	entries, err = statusEntries(repoPath, append([]string{"-uall", "--"}, untrackedDirs...)...)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		path, _ := strings.CutPrefix(e, "?? ")
		if !nested[strings.TrimSuffix(path, "/")] {
			return false, nil
		}
	}
	return true, nil
}

// ChangedFiles counts the changed and untracked paths in the working tree.
func ChangedFiles(repoPath string) (int, error) {
	entries, err := statusEntries(repoPath)
	return len(entries), err
}

// LocalOnlyCommits counts the commits on HEAD that no remote-tracking
// branch and no other local branch contains: work that exists only in
// this checkout. branch is HEAD's own branch, or "" when detached.
func LocalOnlyCommits(repoPath, branch string) (int, error) {
	args := []string{"rev-list", "--count", "HEAD", "--not", "--remotes"}
	if branch != "" {
		// --exclude applies to the --branches that follows it.
		args = append(args, "--exclude="+branch)
	}
	out, err := run(repoPath, append(args, "--branches")...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// statusEntries returns git status --porcelain entries, unquoted.
func statusEntries(repoPath string, extra ...string) ([]string, error) {
	args := append([]string{"status", "--porcelain", "-z"}, extra...)
	out, err := command(repoPath, args...).Output()
	if err != nil {
		return nil, &Error{Args: args, Err: err}
	}
	var entries []string
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if entry != "" {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// nestedWorktrees returns the paths, relative to the top of repoPath's
// working tree, of linked worktrees that live inside it.
func nestedWorktrees(repoPath string) (map[string]bool, error) {
	top, err := run(repoPath, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	worktrees, err := Worktrees(repoPath)
	if err != nil {
		return nil, err
	}
	top = resolvePath(top)
	nested := map[string]bool{}
	for _, wt := range worktrees {
		if wt.Main || wt.Prunable {
			continue
		}
		rel, err := filepath.Rel(top, resolvePath(wt.Path))
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") {
			nested[filepath.ToSlash(rel)] = true
		}
	}
	return nested, nil
}

// resolvePath follows symlinks so paths from different git commands
// compare equal; it returns path unchanged when it cannot be resolved.
func resolvePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

// HasRemote returns true if the given remote exists.
func HasRemote(repoPath, remote string) bool {
	_, err := run(repoPath, "remote", "get-url", remote)
	return err == nil
}

// Pull pulls from the default remote using the given strategy.
// Valid strategies: "rebase", "merge", "ff-only".
func Pull(repoPath, strategy string) error {
	args := []string{"pull"}
	switch strategy {
	case "rebase":
		args = append(args, "--rebase")
	case "ff-only":
		args = append(args, "--ff-only")
	case "merge", "":
		// default git pull behavior
	default:
		return fmt.Errorf("unknown pull strategy: %q", strategy)
	}
	_, err := run(repoPath, args...)
	return err
}

// StashPush stashes the current working tree changes with the given message.
// It returns true if a stash entry was actually created, false if there was
// nothing to stash (git stash push exits 0 either way).
func StashPush(repoPath, message string) (bool, error) {
	// Capture the stash ref before pushing so we can detect whether a new
	// entry was created. This avoids parsing porcelain output which varies
	// by locale.
	beforeRef, _ := run(repoPath, "rev-parse", "--quiet", "--verify", "refs/stash")

	_, err := run(repoPath, "stash", "push", "-m", message)
	if err != nil {
		return false, err
	}

	afterRef, _ := run(repoPath, "rev-parse", "--quiet", "--verify", "refs/stash")
	return afterRef != beforeRef, nil
}

// StashCreate records the working tree and index changes as a stash commit
// without changing the working tree, the index, or the stash list. It
// returns "" when there is nothing to stash. Untracked files are not included.
func StashCreate(repoPath string) (string, error) {
	return run(repoPath, "stash", "create")
}

// WouldConflict reports whether merging theirs into ours would conflict.
// It works on commits only and never touches the working tree or index.
// Requires git 2.38 or later for merge-tree --write-tree.
func WouldConflict(repoPath, ours, theirs string) (bool, error) {
	// run discards stdout on failure, and this exit status needs it.
	out, err := command(repoPath, "merge-tree", "--write-tree", ours, theirs).Output()
	if err == nil {
		return false, nil
	}
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return false, fmt.Errorf("git merge-tree --write-tree %s %s: %w", ours, theirs, err)
	}
	// Exit status 1 covers both conflicts and invalid input. On conflicts
	// git still prints the resulting tree; on invalid input it prints nothing.
	if exitErr.ExitCode() == 1 && strings.TrimSpace(string(out)) != "" {
		return true, nil
	}
	return false, &Error{Args: []string{"merge-tree", "--write-tree", ours, theirs}, Err: err, Stderr: string(exitErr.Stderr)}
}

// ResetMerge resets the index and the files a failed merge or stash apply
// touched back to HEAD, keeping unrelated working tree changes. It clears
// unmerged entries left by a conflicted stash pop.
func ResetMerge(repoPath string) error {
	_, err := run(repoPath, "reset", "--merge")
	return err
}

// StashPop applies and removes the most recent stash entry.
func StashPop(repoPath string) error {
	_, err := run(repoPath, "stash", "pop")
	return err
}

// RebaseAbort aborts an in-progress rebase, restoring the branch to its pre-rebase state.
func RebaseAbort(repoPath string) error {
	_, err := run(repoPath, "rebase", "--abort")
	return err
}

// MergeAbort aborts an in-progress merge, restoring the branch to its pre-merge state.
func MergeAbort(repoPath string) error {
	_, err := run(repoPath, "merge", "--abort")
	return err
}

// MergeBase returns the best common ancestor commit between two refs.
func MergeBase(repoPath, ref1, ref2 string) (string, error) {
	return run(repoPath, "merge-base", ref1, ref2)
}

// MergeTree performs a three-way merge-tree between base, local, and remote tree-ish
// references. It returns the merge output, whether conflicts were detected, and any error.
// This is a read-only operation that does not modify the working tree.
func MergeTree(repoPath, base, local, remote string) (mergeOutput string, conflicted bool, err error) {
	out, err := command(repoPath, "merge-tree", base, local, remote).CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		// merge-tree exits non-zero on conflicts in some versions
		return output, true, nil
	}
	// Old-style merge-tree outputs conflict markers when there are conflicts.
	hasConflicts := strings.Contains(output, "<<<<<<")
	return output, hasConflicts, nil
}

// Checkout switches to the given branch.
func Checkout(repoPath, branch string) error {
	_, err := run(repoPath, "checkout", branch)
	return err
}

// CreateTag creates a lightweight tag at the given ref.
func CreateTag(repoPath, tagName, ref string) error {
	_, err := run(repoPath, "tag", tagName, ref)
	return err
}

// CommitsAheadBehind returns the number of commits that branch is ahead of and
// behind base. This uses rev-list to count commits reachable from one ref but
// not the other.
func CommitsAheadBehind(repoPath, branch, base string) (ahead, behind int, err error) {
	out, err := run(repoPath, "rev-list", "--left-right", "--count", base+"..."+branch)
	if err != nil {
		return 0, 0, err
	}
	_, err = fmt.Sscanf(out, "%d\t%d", &behind, &ahead)
	if err != nil {
		return 0, 0, fmt.Errorf("parsing rev-list output %q: %w", out, err)
	}
	return ahead, behind, nil
}

// RevListCount runs git rev-list --count with the given spec and returns the count.
// This is useful for checking how many commits one ref is ahead/behind another,
// e.g. RevListCount(repo, "HEAD..origin/main") returns how many commits HEAD is behind.
func RevListCount(repoPath, spec string) (int, error) {
	out, err := run(repoPath, "rev-list", "--count", spec)
	if err != nil {
		return 0, err
	}
	count, err := strconv.Atoi(out)
	if err != nil {
		return 0, fmt.Errorf("parsing rev-list count output %q: %w", out, err)
	}
	return count, nil
}

// HasRemoteBranch returns true if the given branch exists on the specified remote.
func HasRemoteBranch(repoPath, remote, branch string) (bool, error) {
	out, err := run(repoPath, "branch", "-r", "--list", remote+"/"+branch)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// CommitSubject returns the subject line of the latest commit on the given ref.
func CommitSubject(repoPath, ref string) (string, error) {
	return run(repoPath, "log", "-1", "--format=%s", ref)
}

// ConfigValue returns the value of a git config key in the given repo.
func ConfigValue(repoPath, key string) (string, error) {
	return run(repoPath, "config", key)
}

// CommitAuthors returns the unique author emails of the commits reachable
// from any of tips but not from base: everyone who contributed to those
// refs since they diverged from base.
func CommitAuthors(repoPath, base string, tips ...string) ([]string, error) {
	args := append([]string{"log", "--format=%ae"}, tips...)
	out, err := run(repoPath, append(args, "--not", base)...)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	seen := make(map[string]bool)
	var authors []string
	for _, email := range splitNonEmpty(out) {
		if !seen[email] {
			seen[email] = true
			authors = append(authors, email)
		}
	}
	return authors, nil
}

// HasUpstream returns true if the given branch has a remote tracking branch configured.
func HasUpstream(repoPath, branch string) bool {
	_, err := run(repoPath, "rev-parse", "--abbrev-ref", branch+"@{upstream}")
	return err == nil
}

// ConflictState returns the type of in-progress operation in the repo, if any.
// Returns "rebase", "merge", "cherry-pick", or "" if the repo is in a normal state.
func ConflictState(repoPath string) string {
	gitDir, err := run(repoPath, "rev-parse", "--git-dir")
	if err != nil {
		return ""
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(repoPath, gitDir)
	}

	if info, err := os.Stat(filepath.Join(gitDir, "rebase-merge")); err == nil && info.IsDir() {
		return "rebase"
	}
	if info, err := os.Stat(filepath.Join(gitDir, "rebase-apply")); err == nil && info.IsDir() {
		return "rebase"
	}
	if _, err := os.Stat(filepath.Join(gitDir, "MERGE_HEAD")); err == nil {
		return "merge"
	}
	if _, err := os.Stat(filepath.Join(gitDir, "CHERRY_PICK_HEAD")); err == nil {
		return "cherry-pick"
	}
	return ""
}

// splitNonEmpty splits a newline-separated string and returns non-empty lines.
func splitNonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	var result []string
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			result = append(result, line)
		}
	}
	return result
}
