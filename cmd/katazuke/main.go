// Package main provides the katazuke CLI tool for workspace maintenance.
package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/huh/v2"
	"github.com/alecthomas/kong"

	"github.com/agrahamlincoln/katazuke/internal/branches"
	"github.com/agrahamlincoln/katazuke/internal/config"
	ghclient "github.com/agrahamlincoln/katazuke/internal/github"
	"github.com/agrahamlincoln/katazuke/internal/merge"
	"github.com/agrahamlincoln/katazuke/internal/metrics"
	"github.com/agrahamlincoln/katazuke/internal/oplog"
	"github.com/agrahamlincoln/katazuke/internal/parallel"
	"github.com/agrahamlincoln/katazuke/internal/scanner"
	"github.com/agrahamlincoln/katazuke/pkg/git"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// CLI defines the top-level command structure for katazuke.
type CLI struct {
	DryRun      bool   `name:"dry-run" short:"n" help:"Show what would be done without making changes."`
	Verbose     bool   `name:"verbose" short:"v" help:"Verbose output."`
	Global      bool   `name:"global" short:"g" help:"Operate on all repositories instead of just the current one."`
	ProjectsDir string `name:"projects-dir" short:"p" help:"Projects directory (default: from config file, or ~/projects)." default:"" env:"KATAZUKE_PROJECTS_DIR"`

	Branches BranchesCmd `cmd:"" help:"Manage branches across repositories."`
	Repos    ReposCmd    `cmd:"" help:"Manage repository checkouts."`
	Audit    AuditCmd    `cmd:"" help:"Run full workspace audit."`
	Sync     SyncCmd     `cmd:"" help:"Sync all repositories."`
	Init     InitCmd     `cmd:"" help:"Create .katazuke index file interactively."`
	Log      LogCmd      `cmd:"" help:"Show recent operations."`
	Version  VersionCmd  `cmd:"" help:"Show version information."`
}

// BranchesCmd handles branch management across repositories.
type BranchesCmd struct {
	Merged    bool `help:"Filter to only merged branches."`
	Stale     bool `help:"Filter to only stale branches."`
	StaleDays int  `name:"stale-days" help:"Days before a branch is considered stale (only applies to stale filtering)." default:"30"`
}

// Run executes the branches command.
// When neither --merged nor --stale is specified, both are shown.
func (c *BranchesCmd) Run(globals *CLI) error {
	showBoth := !c.Merged && !c.Stale

	if c.Merged || showBoth {
		if err := c.runMerged(globals); err != nil {
			return err
		}
	}

	if c.Stale || showBoth {
		if err := c.runStale(globals); err != nil {
			return err
		}
	}

	return nil
}

func (c *BranchesCmd) runMerged(globals *CLI) error {
	if globals.Verbose {
		enableVerboseLogging()
	}

	// Metrics and operation log are best-effort. Logging errors are
	// intentionally discarded because they must never interrupt the
	// user's workflow or cause a command to fail.
	ml := metrics.NewOrNil()
	defer func() { _ = ml.Close() }()
	ol := oplog.NewOrNil()
	defer func() { _ = ol.Close() }()

	var flags []string
	if globals.DryRun {
		flags = append(flags, "--dry-run")
	}
	if globals.Verbose {
		flags = append(flags, "--verbose")
	}
	_ = ml.LogCommand("branches --merged", flags)

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	scanStart := time.Now()
	repos, isLocal, err := resolveRepos(globals, cfg)
	if err != nil {
		return err
	}

	slog.Debug("found repositories", "count", len(repos))

	workers := cfg.Workers
	slog.Debug("using worker pool", "workers", workers)
	printRepoCount("Scanning", len(repos), isLocal, " for merged branches...")

	gh := newGitHubClient(cfg.GithubToken)
	detector := merge.NewDetector(merge.RealGitChecker{}, gh)
	merged, err := branches.FindMerged(repos, detector, workers, progressPrinter())
	if err != nil {
		return fmt.Errorf("finding merged branches: %w", err)
	}
	_ = ml.LogPerf(len(repos), int(time.Since(scanStart).Milliseconds()))

	// Enrich GitHub-detected branches with merge method (merge vs squash).
	merged = branches.EnrichMergeMethod(merged, gh, workers)

	if len(merged) == 0 {
		fmt.Println("No merged branches found.")
		return nil
	}

	printMergedSummary(merged)

	if globals.DryRun {
		return nil
	}

	selected, err := promptForDeletion(merged)
	if err != nil {
		return err
	}

	// Log suggestion events for each merged branch.
	selectedSet := make(map[string]bool, len(selected))
	for _, s := range selected {
		selectedSet[s.RepoPath+":"+s.Branch] = true
	}
	for _, m := range merged {
		accepted := selectedSet[m.RepoPath+":"+m.Branch]
		fp := branchFingerprint(m.RepoPath, m.Branch)
		ageDays := int(time.Since(m.LastCommit).Hours() / 24)
		_ = ml.LogSuggestion("delete_merged_branch", fp, accepted, ageDays)
	}

	if len(selected) == 0 {
		fmt.Println("No branches selected for deletion.")
		return nil
	}

	deleteRemote, err := promptForRemoteDeletion(selected)
	if err != nil {
		return err
	}

	return deleteSelectedBranches(selected, deleteRemote, ol)
}

// mergedSummaryThreshold is the number of branches above which the
// merged summary shows per-repo counts instead of individual branches.
const mergedSummaryThreshold = 25

func printMergedSummary(merged []branches.MergedBranch) {
	fmt.Printf("\n%s\n\n", bold.Sprintf("Found %d merged branch(es):", len(merged)))

	if len(merged) > mergedSummaryThreshold {
		counts := make(map[string]int)
		var order []string
		for _, m := range merged {
			if counts[m.RepoName] == 0 {
				order = append(order, m.RepoName)
			}
			counts[m.RepoName]++
		}
		for _, repo := range order {
			noun := "branches"
			if counts[repo] == 1 {
				noun = "branch"
			}
			fmt.Printf("  %s  %s\n", bold.Sprint(repo), dim.Sprintf("(%d %s)", counts[repo], noun))
		}
	} else {
		currentRepo := ""
		for _, m := range merged {
			if m.RepoName != currentRepo {
				currentRepo = m.RepoName
				fmt.Printf("  %s\n", bold.Sprint(m.RepoName))
			}
			age := formatAge(m.LastCommit)
			prInfo := mergedPRSuffix(m)
			fmt.Printf("    %s  %s\n", m.Branch, dim.Sprintf("(%s%s)", age, prInfo))
			if m.Worktree != "" {
				fmt.Printf("      %s\n", dim.Sprintf("checked out in worktree %s", m.Worktree))
			}
		}
	}
	fmt.Println()
}

// mergedPRSuffix returns a formatted string with PR info for display in the
// merged branch summary. Returns "" if no PR info is available.
func mergedPRSuffix(m branches.MergedBranch) string {
	if m.PRNumber == 0 {
		// GitHub-detected branches (ForceDelete) with no PR info still
		// deserve a hint; git-detected merges need no suffix.
		if m.ForceDelete {
			return ", merged"
		}
		return ""
	}
	method := ""
	if m.MergeMethod != "" {
		method = m.MergeMethod + "-"
	}
	if !m.PRMergedAt.IsZero() {
		return fmt.Sprintf(", PR #%d %smerged %s", m.PRNumber, method, m.PRMergedAt.Format("Jan 2"))
	}
	return fmt.Sprintf(", PR #%d %smerged", m.PRNumber, method)
}

func promptForDeletion(merged []branches.MergedBranch) ([]branches.MergedBranch, error) {
	options := make([]huh.Option[int], len(merged))
	for i, m := range merged {
		options[i] = huh.NewOption(m.Label(), i)
	}

	var selectedIndices []int
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewMultiSelect[int]().
				Title("Select branches to delete").
				Options(options...).
				Height(15).
				Value(&selectedIndices),
		),
	)

	if err := form.Run(); err != nil {
		return nil, fmt.Errorf("prompt failed: %w", err)
	}

	selected := make([]branches.MergedBranch, len(selectedIndices))
	for i, idx := range selectedIndices {
		selected[i] = merged[idx]
	}
	return selected, nil
}

// promptForRemoteDeletion asks the user whether to also delete remote branches,
// but only if any of the selected branches have a remote counterpart.
func promptForRemoteDeletion(selected []branches.MergedBranch) (bool, error) {
	hasAnyRemote := slices.ContainsFunc(selected, func(m branches.MergedBranch) bool {
		return m.HasRemote
	})
	if !hasAnyRemote {
		return false, nil
	}

	var deleteRemote bool
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewConfirm().
				Title("Also delete remote branches on origin?").
				Value(&deleteRemote),
		),
	)
	if err := form.Run(); err != nil {
		return false, fmt.Errorf("prompt failed: %w", err)
	}
	return deleteRemote, nil
}

// branchToDelete holds the common fields needed to delete any branch,
// regardless of whether it came from the merged or stale workflow.
type branchToDelete struct {
	repoPath  string
	repoName  string
	branch    string
	hasRemote bool
	// canDeleteRemote is false for automation branches and branches
	// with other contributors, preventing remote deletion even when
	// the user opts in.
	canDeleteRemote bool
	// forceLocal controls whether git branch -D (force) is used instead
	// of -d. Required for squash-merged branches that git does not
	// recognize as merged, and for stale branches.
	forceLocal bool
	// worktree is the linked worktree that has the branch checked out.
	// It is removed before the branch.
	worktree string
}

// deleteBranches deletes branches locally and optionally their remote
// counterparts. Each branch's forceLocal field controls whether
// git branch -D (force) is used for that specific branch. Successful
// operations are logged to the oplog with the branch SHA for recovery.
func deleteBranches(toDelete []branchToDelete, deleteRemote bool, ol *oplog.Logger) error {
	var localFailed []string
	var remoteFailed []string
	remoteDeleted := 0
	total := len(toDelete)

	// A worktree whose directory is gone still holds its branch, and git
	// refuses to delete it until the record is pruned.
	pruned := map[string]bool{}
	for _, b := range toDelete {
		if !pruned[b.repoPath] {
			pruned[b.repoPath] = true
			if err := git.PruneWorktrees(b.repoPath); err != nil {
				slog.Debug("could not prune worktrees", "repo", b.repoName, "error", err)
			}
		}
	}

	for i, b := range toDelete {
		fmt.Print(clearLine)
		label := fmt.Sprintf("%s: %s", b.repoName, b.branch)
		localOK, deletedRemote, remoteOK := deleteBranch(b, deleteRemote, ol)
		if !localOK {
			localFailed = append(localFailed, label)
		}
		if deletedRemote {
			remoteDeleted++
		}
		if !remoteOK {
			remoteFailed = append(remoteFailed, label)
		}
		if remaining := total - (i + 1); remaining > 0 {
			fmt.Printf("%s  %s %d remaining...", clearLine, dim.Sprintf("[%d/%d]", i+1, total), remaining)
		}
	}

	fmt.Print(clearLine)
	printDeleteSummary(total-len(localFailed), remoteDeleted)
	return deleteFailures(localFailed, remoteFailed)
}

// deleteBranch deletes one branch locally and, when requested and allowed,
// on origin. It reports whether the local delete succeeded, whether the
// remote branch was deleted, and whether the remote step avoided a failure;
// a remote that was skipped or already gone counts as no failure.
func deleteBranch(b branchToDelete, deleteRemote bool, ol *oplog.Logger) (localOK, deletedRemote, remoteOK bool) {
	// Capture SHA before deletion for audit recovery.
	sha, err := git.RevParse(b.repoPath, b.branch)
	if err != nil {
		slog.Debug("could not capture SHA before deletion",
			"repo", b.repoName, "branch", b.branch, "error", err)
	}
	remoteURL, _ := git.RemoteURL(b.repoPath, "origin")

	if b.worktree != "" {
		slog.Debug("removing worktree", "repo", b.repoName, "branch", b.branch, "worktree", b.worktree)
		if err := git.RemoveWorktree(b.repoPath, b.worktree); err != nil {
			fmt.Printf("  %s %s: %s (%v)\n", red.Sprint("[fail]"), b.repoName, b.branch, err)
			return false, false, true
		}
	}

	slog.Debug("deleting branch", "repo", b.repoName, "branch", b.branch)
	if err := git.DeleteLocalBranch(b.repoPath, b.branch, b.forceLocal); err != nil {
		fmt.Printf("  %s %s: %s (%v)\n", red.Sprint("[fail]"), b.repoName, b.branch, err)
		return false, false, true
	}
	if b.worktree != "" {
		fmt.Printf("  %s %s: %s (and its worktree)\n", green.Sprint("[deleted]"), b.repoName, b.branch)
	} else {
		fmt.Printf("  %s %s: %s\n", green.Sprint("[deleted]"), b.repoName, b.branch)
	}

	remoteOK = true
	if deleteRemote && b.hasRemote && b.canDeleteRemote {
		deletedRemote, remoteOK = deleteRemoteBranch(b)
	}

	// Log after successful local deletion so the oplog only records
	// operations that actually happened.
	_ = ol.Log(oplog.Operation{
		Type:          oplog.OpDeleteBranch,
		RepoPath:      b.repoPath,
		Branch:        b.branch,
		CommitSHA:     sha,
		RemoteURL:     remoteURL,
		WasForce:      b.forceLocal,
		DeletedRemote: deletedRemote,
	})
	return true, deletedRemote, remoteOK
}

// deleteRemoteBranch deletes the branch on origin. It reports whether the
// branch was deleted and whether the attempt avoided a failure; a branch
// already gone from origin is not a failure.
func deleteRemoteBranch(b branchToDelete) (deleted, ok bool) {
	err := git.DeleteRemoteBranch(b.repoPath, "origin", b.branch)
	switch {
	case err == nil:
		fmt.Printf("  %s %s: %s (remote)\n", green.Sprint("[deleted]"), b.repoName, b.branch)
		return true, true
	case remoteAlreadyGone(b):
		fmt.Printf("  %s %s: %s (remote already deleted)\n", yellow.Sprint("[skip]"), b.repoName, b.branch)
		return false, true
	default:
		fmt.Printf("  %s %s: %s remote (%v)\n", red.Sprint("[fail]"), b.repoName, b.branch, err)
		return false, false
	}
}

// printDeleteSummary prints the deleted-branch totals after a batch.
func printDeleteSummary(localDeleted, remoteDeleted int) {
	fmt.Println()
	if localDeleted > 0 {
		fmt.Println(bold.Sprintf("Deleted %d branch(es).", localDeleted))
	}
	if remoteDeleted > 0 {
		fmt.Println(bold.Sprintf("Deleted %d remote branch(es).", remoteDeleted))
	}
}

// deleteFailures combines local and remote failures into one error, or
// returns nil when there were none.
func deleteFailures(localFailed, remoteFailed []string) error {
	var errParts []string
	if len(localFailed) > 0 {
		errParts = append(errParts, fmt.Sprintf("failed to delete %d local branch(es): %s",
			len(localFailed), strings.Join(localFailed, ", ")))
	}
	if len(remoteFailed) > 0 {
		errParts = append(errParts, fmt.Sprintf("failed to delete %d remote branch(es): %s",
			len(remoteFailed), strings.Join(remoteFailed, ", ")))
	}
	if len(errParts) > 0 {
		return errors.New(strings.Join(errParts, "; "))
	}
	return nil
}

func deleteSelectedBranches(selected []branches.MergedBranch, deleteRemote bool, ol *oplog.Logger) error {
	toDelete := make([]branchToDelete, len(selected))
	for i, m := range selected {
		toDelete[i] = branchToDelete{
			repoPath:        m.RepoPath,
			repoName:        m.RepoName,
			branch:          m.Branch,
			hasRemote:       m.HasRemote,
			canDeleteRemote: true,
			forceLocal:      m.ForceDelete,
			worktree:        m.Worktree,
		}
	}
	return deleteBranches(toDelete, deleteRemote, ol)
}

func (c *BranchesCmd) runStale(globals *CLI) error {
	if globals.Verbose {
		enableVerboseLogging()
	}

	// Metrics and oplog errors are discarded; see comment in runMerged.
	ml := metrics.NewOrNil()
	defer func() { _ = ml.Close() }()
	ol := oplog.NewOrNil()
	defer func() { _ = ol.Close() }()

	var flags []string
	if globals.DryRun {
		flags = append(flags, "--dry-run")
	}
	if globals.Verbose {
		flags = append(flags, "--verbose")
	}
	flags = append(flags, fmt.Sprintf("--stale-days=%d", c.StaleDays))
	_ = ml.LogCommand("branches --stale", flags)

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	scanStart := time.Now()
	repos, isLocal, err := resolveRepos(globals, cfg)
	if err != nil {
		return err
	}

	staleDays := c.StaleDays
	if staleDays <= 0 {
		staleDays = cfg.StaleThresholdDays
	}

	slog.Debug("found repositories", "count", len(repos))

	workers := cfg.Workers
	slog.Debug("using worker pool", "workers", workers)
	printRepoCount("Scanning", len(repos), isLocal, " for stale branches...")

	gh := newGitHubClient(cfg.GithubToken)
	detector := merge.NewDetector(merge.RealGitChecker{}, gh)

	threshold := time.Duration(staleDays) * 24 * time.Hour
	stale, err := branches.FindStale(repos, threshold, detector, workers, progressPrinter())
	if err != nil {
		return fmt.Errorf("finding stale branches: %w", err)
	}
	_ = ml.LogPerf(len(repos), int(time.Since(scanStart).Milliseconds()))

	// Filter out branches with open PRs using GitHub API.
	stale = filterByPRStatus(stale, gh, workers)

	if len(stale) == 0 {
		fmt.Println("No stale branches found.")
		return nil
	}

	printStaleAnalysisSummary(stale, staleDays)
	printStaleSummary(stale)

	if globals.DryRun {
		return nil
	}

	return promptAndExecuteStaleActions(stale, ml, ol)
}

// prCheckResult pairs a stale branch with the outcome of its PR status check.
type prCheckResult struct {
	branch  branches.StaleBranch
	exclude bool
}

// filterByPRStatus uses the GitHub API to exclude branches with open PRs
// from the stale list. Branches whose PRs were merged are kept as cleanup
// candidates. When the API call fails the branch stays listed but is
// marked PRUnchecked, which keeps it out of the safe tier.
func filterByPRStatus(stale []branches.StaleBranch, gh *ghclient.Client, workers int) []branches.StaleBranch {
	slog.Debug("checking PR status for stale branches", "count", len(stale))

	fmt.Printf("Checking PR status for %d branches...\n", len(stale))

	results := parallel.Run(stale, workers, func(s branches.StaleBranch) prCheckResult {
		if !s.HasRemote {
			return prCheckResult{branch: s}
		}

		remote, err := git.RemoteURL(s.RepoPath, "origin")
		if err != nil {
			return prCheckResult{branch: s}
		}

		owner, repo, ok := ghclient.ParseGitHubRemote(remote)
		if !ok {
			return prCheckResult{branch: s}
		}

		info, err := gh.BranchPRInfo(owner, repo, s.Branch)
		if err != nil {
			slog.Debug("could not check PR status, keeping branch for review",
				"repo", s.RepoName, "branch", s.Branch, "error", err)
			s.PRUnchecked = true
			return prCheckResult{branch: s}
		}

		if info.State == ghclient.PRStateOpen {
			slog.Debug("excluding branch with open PR",
				"repo", s.RepoName, "branch", s.Branch)
			return prCheckResult{branch: s, exclude: true}
		}

		if info.State == ghclient.PRStateMerged {
			// Verify local branch tip matches the PR's head SHA
			// to prevent false positives from reused branch names.
			localSHA, shaErr := git.RevParse(s.RepoPath, s.Branch)
			if shaErr == nil && localSHA == info.HeadSHA {
				s.PRNumber = info.Number
				s.PRMergedAt = info.MergedAt
			}
		}

		return prCheckResult{branch: s}
	}, func(completed, total int, _ prCheckResult) {
		remaining := total - completed
		if remaining > 0 {
			fmt.Printf("%s  %s", clearLine, dim.Sprintf("[%d/%d]", completed, total))
		} else {
			fmt.Print(clearLine)
		}
	})

	filtered := make([]branches.StaleBranch, 0, len(stale))
	for _, r := range results {
		if !r.exclude {
			filtered = append(filtered, r.branch)
		}
	}
	return filtered
}

// printStaleAnalysisSummary displays what criteria were checked to determine
// branch safety, helping users understand why branches were categorized.
func printStaleAnalysisSummary(stale []branches.StaleBranch, staleDays int) {
	// Count how many branches have remotes and are own branches.
	hasRemote := 0
	ownBranch := 0
	unchecked := 0
	for _, s := range stale {
		if s.HasRemote {
			hasRemote++
		}
		if s.IsOwnBranch {
			ownBranch++
		}
		if s.PRUnchecked {
			unchecked++
		}
	}

	fmt.Println()
	fmt.Println(bold.Sprint("Safety checks completed:"))
	fmt.Printf("  %s Verified commit authorship (%d branches are yours)\n", green.Sprint("✓"), ownBranch)
	fmt.Printf("  %s Confirmed remote backup status (%d have remote backups)\n", green.Sprint("✓"), hasRemote)
	if unchecked > 0 {
		fmt.Printf("  %s Could not check pull requests for %d branches (left for review)\n", yellow.Sprint("!"), unchecked)
	} else {
		fmt.Printf("  %s Excluded branches with open pull requests\n", green.Sprint("✓"))
	}
	fmt.Printf("  %s Applied %d-day staleness threshold\n", green.Sprint("✓"), staleDays)
	fmt.Println()
}

func printStaleSummary(stale []branches.StaleBranch) {
	fmt.Printf("\n%s\n\n", bold.Sprintf("Found %d stale branch(es):", len(stale)))

	currentRepo := ""
	for _, s := range stale {
		if s.RepoName != currentRepo {
			currentRepo = s.RepoName
			fmt.Printf("  %s\n", bold.Sprint(s.RepoName))
		}

		scope := "local only"
		if s.HasRemote {
			scope = "local + remote"
		}

		age := formatAge(s.LastCommit)
		subject := truncate(s.LastCommitMessage, maxCommitSummaryLen)

		// Highlight local-only branches with commits ahead to warn about data loss.
		aheadStr := fmt.Sprintf("+%d", s.CommitsAhead)
		if s.IsLocalOnly && s.CommitsAhead > 0 {
			aheadStr = yellow.Sprintf("+%d", s.CommitsAhead)
		}

		fmt.Printf("    %s (%s)  %s  %s  %s/-%d\n",
			s.Branch,
			scope,
			dim.Sprintf("last commit %s", age),
			dim.Sprint(subject),
			aheadStr, s.CommitsBehind,
		)
	}
	fmt.Println()
}

// maxCommitSummaryLen is the maximum characters for commit messages in the
// stale branch summary view.
const maxCommitSummaryLen = 50

// clearLine is the ANSI escape sequence to move the cursor to the start
// of the line and erase its contents.
const clearLine = "\r\033[2K"

// printRepoCount prints a status line like "Scanning 42 repositories for merged branches..."
// In local mode it always says "1 repository" instead of the count.
func printRepoCount(verb string, count int, isLocal bool, suffix string) {
	if isLocal {
		fmt.Printf("%s 1 repository%s\n", verb, suffix)
	} else {
		fmt.Printf("%s %d repositories%s\n", verb, count, suffix)
	}
}

// progressPrinter returns a callback that displays an inline progress
// counter. The line is cleared when all items complete.
func progressPrinter() func(completed, total int) {
	return func(completed, total int) {
		remaining := total - completed
		if remaining > 0 {
			fmt.Printf("%s  %s %d remaining...",
				clearLine, dim.Sprintf("[%d/%d]", completed, total), remaining)
		} else {
			fmt.Print(clearLine)
		}
	}
}

// promptAndExecuteStaleActions categorizes stale branches into safety tiers,
// presents a multi-select per tier, and deletes the selected branches.
func promptAndExecuteStaleActions(stale []branches.StaleBranch, ml *metrics.Logger, ol *oplog.Logger) error {
	safe, automation, review := categorizeStaleBranches(stale)

	tiers := []struct {
		title       string
		description string
		branches    []branches.StaleBranch
		preselect   bool
	}{
		{
			"Safe to delete",
			"Branches you authored that have remote backups. Verified: you're the sole author, work exists remotely.",
			safe, true,
		},
		{
			"Automation branches",
			"Created by tools like Dependabot or Renovate. The remote tool manages these.",
			automation, true,
		},
		{
			"Needs review",
			"Local-only or other-author branches. Check before deleting -- work may not exist elsewhere.",
			review, false,
		},
	}

	var selected []branches.StaleBranch
	for _, tier := range tiers {
		if len(tier.branches) == 0 {
			continue
		}
		tierSelected, err := promptTierSelection(tier.title, tier.description, tier.branches, tier.preselect)
		if err != nil {
			return err
		}
		selected = append(selected, tierSelected...)
	}

	// Log metrics for all branches.
	selectedSet := make(map[string]bool, len(selected))
	for _, s := range selected {
		selectedSet[s.RepoPath+":"+s.Branch] = true
	}
	for _, s := range stale {
		fp := branchFingerprint(s.RepoPath, s.Branch)
		ageDays := int(time.Since(s.LastCommit).Hours() / 24)
		_ = ml.LogSuggestion("delete_stale_branch", fp, selectedSet[s.RepoPath+":"+s.Branch], ageDays)
	}

	if len(selected) == 0 {
		fmt.Println("No branches selected for deletion.")
		return nil
	}

	deleteRemote, err := promptForStaleRemoteDeletion(selected)
	if err != nil {
		return err
	}

	return executeStaleDeletes(selected, deleteRemote, ol)
}

// categorizeStaleBranches groups branches into safety tiers for the
// multi-select UI. Automation branches are always in their own tier
// regardless of other properties. Own branches with remotes are "safe"
// because the work exists elsewhere. Everything else (local-only,
// other-author, PR state unknown) needs manual review.
func categorizeStaleBranches(stale []branches.StaleBranch) (safe, automation, review []branches.StaleBranch) {
	for _, s := range stale {
		switch {
		case s.IsAutomation:
			automation = append(automation, s)
		case s.HasRemote && s.IsOwnBranch && !s.PRUnchecked:
			safe = append(safe, s)
		default:
			review = append(review, s)
		}
	}
	return
}

// promptTierSelection presents a multi-select for a single tier of stale
// branches. Returns the branches the user selected for deletion.
func promptTierSelection(title, description string, tier []branches.StaleBranch, preselect bool) ([]branches.StaleBranch, error) {
	options := make([]huh.Option[int], len(tier))
	for i, s := range tier {
		options[i] = huh.NewOption(staleBranchLabel(s), i).Selected(preselect)
	}

	var selectedIndices []int
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewMultiSelect[int]().
				Title(title).
				Description(description).
				Options(options...).
				Height(15).
				Value(&selectedIndices),
		),
	)

	if err := form.Run(); err != nil {
		return nil, fmt.Errorf("prompt failed: %w", err)
	}

	result := make([]branches.StaleBranch, len(selectedIndices))
	for i, idx := range selectedIndices {
		result[i] = tier[idx]
	}
	return result, nil
}

// staleBranchLabel builds a display label for a stale branch option including
// scope, age, commit subject, commit delta, and PR merge info.
func staleBranchLabel(s branches.StaleBranch) string {
	scope := "local only"
	if s.HasRemote {
		scope = "backed up remotely"
	}

	age := formatAge(s.LastCommit)
	subject := truncate(s.LastCommitMessage, maxCommitSummaryLen)

	label := fmt.Sprintf("%s: %s (%s) - last commit %s", s.RepoName, s.Branch, scope, age)
	if subject != "" {
		label += ` - "` + subject + `"`
	}
	label += fmt.Sprintf(" +%d/-%d", s.CommitsAhead, s.CommitsBehind)

	if s.PRUnchecked {
		label += " [PR status unknown]"
	}
	if s.PRNumber > 0 {
		if !s.PRMergedAt.IsZero() {
			label += fmt.Sprintf(" [merged PR #%d on %s]", s.PRNumber, s.PRMergedAt.Format("Jan 2, 2006"))
		} else {
			label += fmt.Sprintf(" [merged PR #%d]", s.PRNumber)
		}
	}

	return label
}

// promptForStaleRemoteDeletion asks whether to also delete remote branches
// when any of the selected stale branches have a remote that is safe to delete.
func promptForStaleRemoteDeletion(selected []branches.StaleBranch) (bool, error) {
	hasRemote := slices.ContainsFunc(selected, func(s branches.StaleBranch) bool {
		return s.HasRemote && safeToDeleteRemote(s)
	})
	if !hasRemote {
		return false, nil
	}

	var deleteRemote bool
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewConfirm().
				Title("Also delete remote branches on origin?").
				Description("Only your own branches will be deleted remotely. Automation and other-author branches are skipped.").
				Value(&deleteRemote),
		),
	)
	if err := form.Run(); err != nil {
		return false, fmt.Errorf("prompt failed: %w", err)
	}
	return deleteRemote, nil
}

// remoteAlreadyGone reports whether a failed remote delete failed because
// the branch no longer exists there. It asks the remote rather than
// parsing git's error, which is translated and varies between versions.
func remoteAlreadyGone(b branchToDelete) bool {
	exists, err := git.RemoteBranchExists(b.repoPath, "origin", b.branch)
	return err == nil && !exists
}

// safeToDeleteRemote returns true if the branch can safely have its remote
// deleted. Automation branches and branches with other contributors should
// never have their remotes deleted by this tool.
func safeToDeleteRemote(s branches.StaleBranch) bool {
	return !s.IsAutomation && s.IsOwnBranch && !s.PRUnchecked
}

// executeStaleDeletes deletes the selected stale branches locally, and
// optionally their remote counterparts where safe.
func executeStaleDeletes(selected []branches.StaleBranch, deleteRemote bool, ol *oplog.Logger) error {
	toDelete := make([]branchToDelete, len(selected))
	for i, s := range selected {
		toDelete[i] = branchToDelete{
			repoPath:        s.RepoPath,
			repoName:        s.RepoName,
			branch:          s.Branch,
			hasRemote:       s.HasRemote,
			canDeleteRemote: safeToDeleteRemote(s),
			forceLocal:      true,
		}
	}
	return deleteBranches(toDelete, deleteRemote, ol)
}

// truncate shortens s to at most maxLen runes, ending in "...". It counts
// runes, not bytes, so a multi-byte character is never split.
func truncate(s string, maxLen int) string {
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	return string([]rune(s)[:maxLen-3]) + "..."
}

func formatAge(t time.Time) string {
	if t.IsZero() {
		return "unknown date"
	}
	days := int(time.Since(t).Hours() / 24)
	switch {
	case days == 0:
		return "today"
	case days == 1:
		return "1 day ago"
	case days < 30:
		return fmt.Sprintf("%d days ago", days)
	case days < 365:
		months := days / 30
		if months == 1 {
			return "1 month ago"
		}
		return fmt.Sprintf("%d months ago", months)
	default:
		years := days / 365
		if years == 1 {
			return "1 year ago"
		}
		return fmt.Sprintf("%d years ago", years)
	}
}

// branchFingerprint returns a stable fingerprint for a branch using the
// repo's remote URL when available, falling back to the repo path.
func branchFingerprint(repoPath, branch string) string {
	remote, err := git.RemoteURL(repoPath, "origin")
	if err != nil || remote == "" {
		remote = repoPath
	}
	return metrics.Fingerprint(remote, branch)
}

// enableVerboseLogging configures the default slog logger to emit debug-level
// messages to stderr.
func enableVerboseLogging() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))
}

// resolveProjectsDir returns the projects directory from the CLI flag if
// provided, otherwise from the loaded config (which has defaults applied).
func resolveProjectsDir(cliValue string, cfg config.Config) string {
	if cliValue != "" {
		return config.ExpandHome(cliValue)
	}
	return cfg.ProjectsDir
}

// resolveRepos determines the set of repositories to operate on. When --global
// is not set and the cwd is inside a git repo, it returns just that single repo
// (local mode). Otherwise it falls back to scanning the full projects directory.
func resolveRepos(globals *CLI, cfg config.Config) (repos []string, isLocal bool, err error) {
	projectsDir := resolveProjectsDir(globals.ProjectsDir, cfg)

	if !globals.Global {
		cwd, wdErr := os.Getwd()
		if wdErr == nil {
			repoRoot, tlErr := git.TopLevel(cwd)
			if tlErr == nil {
				slog.Debug("detected local repo", "root", repoRoot)
				return []string{repoRoot}, true, nil
			}
		}
	}

	slog.Debug("scanning for repositories", "dir", projectsDir)
	repos, err = scanner.Scan(projectsDir, scanner.Options{
		ExcludePatterns: cfg.ExcludePatterns,
	})
	if err != nil {
		return nil, false, fmt.Errorf("scanning repositories: %w", err)
	}
	return repos, false, nil
}

// VersionCmd shows version information.
type VersionCmd struct{}

// noGitHubAccess tells the user what to do when no credentials are found.
const noGitHubAccess = "run gh auth login or set KATAZUKE_GITHUB_TOKEN"

// newGitHubClient builds the GitHub client. Without credentials it prints
// one note saying what is lost: merges done on GitHub, such as squash
// merges, are not detected.
func newGitHubClient(token string) *ghclient.Client {
	gh := ghclient.NewClient(token)
	if !gh.Authenticated() {
		fmt.Println(dim.Sprintf("GitHub not authenticated, so squash-merged branches are not detected (%s).", noGitHubAccess))
	}
	return gh
}

// Run executes the version command.
func (c *VersionCmd) Run() error {
	fmt.Printf("katazuke %s (commit: %s, built: %s)\n", version, commit, date)
	return nil
}

func main() {
	var cli CLI
	ctx := kong.Parse(&cli,
		kong.Name("katazuke"),
		kong.Description(`katazuke (片付け) - "tidying up"

A developer workspace maintenance tool that helps you keep your ~/projects
directory clean and organized by managing stale branches, archived repositories,
and out-of-date checkouts.`),
		kong.UsageOnError(),
	)
	err := ctx.Run(&cli)
	if errors.Is(err, huh.ErrUserAborted) {
		// Ctrl-C at a prompt is a choice, not a failure. Exit with the
		// shell's status for an interrupt.
		fmt.Fprintln(os.Stderr, "Aborted.")
		os.Exit(130)
	}
	ctx.FatalIfErrorf(err)
	// Explicitly exit with 0 on success so tests can verify exit behavior.
	os.Exit(0)
}
