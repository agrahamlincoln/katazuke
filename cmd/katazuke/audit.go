package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/huh/v2"

	"github.com/agrahamlincoln/katazuke/internal/audit"
	"github.com/agrahamlincoln/katazuke/internal/branches"
	"github.com/agrahamlincoln/katazuke/internal/config"
	"github.com/agrahamlincoln/katazuke/internal/merge"
	"github.com/agrahamlincoln/katazuke/internal/metrics"
	"github.com/agrahamlincoln/katazuke/internal/oplog"
	"github.com/agrahamlincoln/katazuke/pkg/git"
)

// AuditCmd handles workspace auditing.
type AuditCmd struct {
	NonGit bool `name:"non-git" help:"Show only non-git directories."`
}

// Run executes the audit command.
func (c *AuditCmd) Run(globals *CLI) error {
	if c.NonGit {
		return c.runNonGit(globals)
	}

	return c.runDashboard(globals)
}

func (c *AuditCmd) runDashboard(globals *CLI) error {
	if globals.Verbose {
		enableVerboseLogging()
	}

	ml := metrics.NewOrNil()
	defer func() { _ = ml.Close() }()

	var flags []string
	if globals.Verbose {
		flags = append(flags, "--verbose")
	}
	_ = ml.LogCommand("audit", flags)

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	repos, isLocal, err := resolveRepos(globals, cfg)
	if err != nil {
		return err
	}

	// projectsDir is only needed for workspace-wide operations.
	var projectsDir string
	if isLocal {
		fmt.Printf("Auditing 1 repository...\n")
	} else {
		projectsDir = resolveProjectsDir(globals.ProjectsDir, cfg)
		fmt.Printf("Auditing %s (%d repos)...\n", projectsDir, len(repos))
	}

	workers := cfg.Workers
	staleDays := cfg.StaleThresholdDays

	// Run analysis sections concurrently. Non-git dir scanning is skipped
	// in local mode because it is inherently workspace-scoped.
	var healthResults []audit.RepoHealth
	var branchResult audit.BranchSummary
	var nonGitDirs []audit.NonRepoDir
	var branchErr, nonGitErr error

	var wg sync.WaitGroup

	wg.Go(func() {
		healthResults = audit.AnalyzeRepoHealth(repos, workers)
	})

	wg.Go(func() {
		branchResult, branchErr = analyzeBranches(repos, staleDays, workers)
	})

	var worktrees []audit.WorktreeWork
	wg.Go(func() {
		worktrees = audit.FindWorktreeWork(repos, workers)
	})

	if !isLocal {
		wg.Go(func() {
			nonGitDirs, nonGitErr = audit.FindNonRepoDirs(projectsDir, audit.Options{
				ExcludePatterns: cfg.ExcludePatterns,
			}, workers)
		})
	}

	wg.Wait()

	if branchErr != nil {
		return fmt.Errorf("analyzing branches: %w", branchErr)
	}
	if nonGitErr != nil {
		return fmt.Errorf("scanning non-git dirs: %w", nonGitErr)
	}

	result := audit.DashboardResult{
		ProjectsDir:   projectsDir,
		RepoCount:     len(repos),
		RepoHealth:    audit.SummarizeHealth(healthResults),
		HealthDetails: healthResults,
		Branches:      branchResult,
		NonGitDirs:    nonGitDirs,
		Worktrees:     worktrees,
		StaleDays:     staleDays,
	}

	printDashboard(result)
	return nil
}

func analyzeBranches(repos []string, staleDays, workers int) (audit.BranchSummary, error) {
	detector := merge.GitOnlyDetector()

	merged, err := branches.FindMerged(repos, detector, workers, nil)
	if err != nil {
		return audit.BranchSummary{}, fmt.Errorf("finding merged branches: %w", err)
	}

	threshold := time.Duration(staleDays) * 24 * time.Hour
	stale, err := branches.FindStale(repos, threshold, detector, workers, nil)
	if err != nil {
		return audit.BranchSummary{}, fmt.Errorf("finding stale branches: %w", err)
	}

	mergedByRepo := make(map[string]int)
	for _, m := range merged {
		mergedByRepo[m.RepoName]++
	}

	staleByRepo := make(map[string]int)
	for _, s := range stale {
		staleByRepo[s.RepoName]++
	}

	return audit.BranchSummary{
		MergedBranches: len(merged),
		MergedRepos:    len(mergedByRepo),
		StaleBranches:  len(stale),
		StaleRepos:     len(staleByRepo),
		MergedByRepo:   sortRepoBranchCounts(mergedByRepo),
		StaleByRepo:    sortRepoBranchCounts(staleByRepo),
	}, nil
}

func sortRepoBranchCounts(counts map[string]int) []audit.RepoBranchCount {
	result := make([]audit.RepoBranchCount, 0, len(counts))
	for name, count := range counts {
		result = append(result, audit.RepoBranchCount{RepoName: name, Count: count})
	}
	slices.SortFunc(result, func(a, b audit.RepoBranchCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.RepoName, b.RepoName))
	})
	return result
}

const maxDetailLines = 5

func printDetailLines(lines []string) {
	limit := min(len(lines), maxDetailLines)
	for _, line := range lines[:limit] {
		fmt.Printf("         %s\n", dim.Sprint(line))
	}
	if remaining := len(lines) - limit; remaining > 0 {
		fmt.Printf("         %s\n", dim.Sprintf("...and %d more", remaining))
	}
}

// byRepoName orders repo health entries by directory name.
func byRepoName(a, b audit.RepoHealth) int {
	return strings.Compare(filepath.Base(a.Path), filepath.Base(b.Path))
}

func printDashboard(r audit.DashboardResult) {
	actionable := printHealthSection(r.RepoHealth, audit.ReposByBucket(r.HealthDetails))
	actionable += printBranchSection(r.Branches, r.StaleDays)
	actionable += printNonGitSection(r.NonGitDirs)
	actionable += printWorktreeSection(r.Worktrees)

	fmt.Println()
	if actionable > 0 {
		fmt.Printf("%s\n", bold.Sprintf("%d actionable %s found.", actionable, plural(actionable, "item", "items")))
	} else {
		fmt.Printf("%s\n", green.Sprint("Workspace is clean."))
	}
}

// plural returns singular when n is 1, otherwise pluralForm.
func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return singular
	}
	return pluralForm
}

// printHealthSection prints the Repository Health section and returns the
// number of actionable buckets it reported.
func printHealthSection(h audit.RepoHealthSummary, buckets audit.HealthBuckets) int {
	actionable := 0
	fmt.Printf("\n%s\n", bold.Sprint("Repository Health:"))
	fmt.Printf("  %s %3d clean and up-to-date\n",
		green.Sprint("ok"), h.CleanUpToDate)
	if h.NeedsManualFix > 0 {
		fmt.Printf("  %s %3d needs manual fix\n",
			red.Sprint("!!"), h.NeedsManualFix)
		printDetailLines(conflictedLines(buckets.Conflicted))
		actionable++
	}
	if h.BehindRemote > 0 {
		fmt.Printf("  %s %3d behind remote         %s\n",
			yellow.Sprint("!!"), h.BehindRemote, dim.Sprint("(run: katazuke sync)"))
		printDetailLines(behindLines(buckets.Behind))
		actionable++
	}
	if h.UncommittedChanges > 0 {
		fmt.Printf("  %s %3d uncommitted changes\n",
			yellow.Sprint("!!"), h.UncommittedChanges)
		printDetailLines(dirtyLines(buckets.Dirty))
		actionable++
	}
	if h.OnNonDefaultBranch > 0 {
		fmt.Printf("  %s %3d on non-default branch\n",
			yellow.Sprint("!!"), h.OnNonDefaultBranch)
		printDetailLines(nonDefaultLines(buckets.NonDefault))
		actionable++
	}
	return actionable
}

func conflictedLines(repos []audit.RepoHealth) []string {
	slices.SortFunc(repos, byRepoName)
	lines := make([]string, len(repos))
	for i, rh := range repos {
		lines[i] = fmt.Sprintf("%s (mid-%s)", filepath.Base(rh.Path), rh.ConflictState)
	}
	return lines
}

func behindLines(repos []audit.RepoHealth) []string {
	slices.SortFunc(repos, func(a, b audit.RepoHealth) int {
		return cmp.Compare(b.BehindRemote, a.BehindRemote)
	})
	lines := make([]string, len(repos))
	for i, rh := range repos {
		lines[i] = fmt.Sprintf("%s (%d %s behind)", filepath.Base(rh.Path),
			rh.BehindRemote, plural(rh.BehindRemote, "commit", "commits"))
	}
	return lines
}

func dirtyLines(repos []audit.RepoHealth) []string {
	slices.SortFunc(repos, byRepoName)
	lines := make([]string, len(repos))
	for i, rh := range repos {
		lines[i] = filepath.Base(rh.Path)
		if rh.BehindRemote > 0 {
			lines[i] += fmt.Sprintf(" (also %d %s behind)",
				rh.BehindRemote, plural(rh.BehindRemote, "commit", "commits"))
		}
	}
	return lines
}

func nonDefaultLines(repos []audit.RepoHealth) []string {
	slices.SortFunc(repos, byRepoName)
	lines := make([]string, len(repos))
	for i, rh := range repos {
		name := filepath.Base(rh.Path)
		switch {
		case rh.CurrentBranch == "":
			lines[i] = fmt.Sprintf("%s (detached HEAD)", name)
		case rh.IsMergedBranch:
			lines[i] = fmt.Sprintf("%s (%s, merged)", name, rh.CurrentBranch)
		default:
			lines[i] = fmt.Sprintf("%s (%s)", name, rh.CurrentBranch)
		}
	}
	return lines
}

// printBranchSection prints the Branch Cleanup section, if there is anything
// to clean up, and returns the number of actionable lines it reported.
func printBranchSection(b audit.BranchSummary, staleDays int) int {
	if b.MergedBranches == 0 && b.StaleBranches == 0 {
		return 0
	}
	actionable := 0
	fmt.Printf("\n%s\n", bold.Sprint("Branch Cleanup:"))
	if b.MergedBranches > 0 {
		fmt.Printf("  %s %3d merged branches across %d repos   %s\n",
			yellow.Sprint("!!"), b.MergedBranches, b.MergedRepos,
			dim.Sprint("(run: katazuke branches --merged)"))
		printDetailLines(branchCountLines(b.MergedByRepo))
		actionable++
	}
	if b.StaleBranches > 0 {
		fmt.Printf("  %s %3d stale branches across %d repos    %s\n",
			yellow.Sprint("!!"), b.StaleBranches, b.StaleRepos,
			dim.Sprintf("(run: katazuke branches --stale --stale-days=%d)", staleDays))
		printDetailLines(branchCountLines(b.StaleByRepo))
		actionable++
	}
	return actionable
}

func branchCountLines(counts []audit.RepoBranchCount) []string {
	lines := make([]string, len(counts))
	for i, rc := range counts {
		lines[i] = fmt.Sprintf("%s (%d %s)", rc.RepoName, rc.Count, plural(rc.Count, "branch", "branches"))
	}
	return lines
}

// printNonGitSection lists non-git directories and returns 1 if there were
// any, 0 otherwise.
func printNonGitSection(dirs []audit.NonRepoDir) int {
	if len(dirs) == 0 {
		return 0
	}
	fmt.Printf("\n%s\n", bold.Sprintf("Non-Git Directories (%d found):", len(dirs)))
	for _, d := range dirs {
		fmt.Printf("  %-20s %8s  %d files\n",
			d.Name, formatSize(d.Size), d.FileCount)
	}
	fmt.Printf("  %s\n", dim.Sprint("(run: katazuke audit --non-git for details)"))
	return 1
}

// printWorktreeSection lists linked worktrees holding work that exists
// nowhere else, which removing them by hand would lose.
func printWorktreeSection(worktrees []audit.WorktreeWork) int {
	if len(worktrees) == 0 {
		return 0
	}
	fmt.Printf("\n%s\n", bold.Sprint("Worktrees:"))
	fmt.Printf("  %s %3d hold work found nowhere else\n", yellow.Sprint("!!"), len(worktrees))
	lines := make([]string, len(worktrees))
	for i, w := range worktrees {
		lines[i] = worktreeLine(w)
	}
	printDetailLines(lines)
	return 1
}

func worktreeLine(w audit.WorktreeWork) string {
	path := w.Path
	if rel, err := filepath.Rel(w.RepoPath, w.Path); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		path = rel
	}
	branch := w.Branch
	if branch == "" {
		branch = "detached"
	}
	var parts []string
	if w.Uncommitted > 0 {
		parts = append(parts, fmt.Sprintf("%d uncommitted %s", w.Uncommitted, plural(w.Uncommitted, "file", "files")))
	}
	if w.Unpushed > 0 {
		parts = append(parts, fmt.Sprintf("%d unpushed %s", w.Unpushed, plural(w.Unpushed, "commit", "commits")))
	}
	if w.Locked {
		lock := "locked"
		if w.LockReason != "" {
			lock += ": " + truncate(strings.ReplaceAll(w.LockReason, "\n", " "), maxCommitSummaryLen)
		}
		parts = append(parts, lock)
	}
	return fmt.Sprintf("%s: %s (%s): %s", w.Repo, path, branch, strings.Join(parts, ", "))
}

func (c *AuditCmd) runNonGit(globals *CLI) error {
	if globals.Verbose {
		enableVerboseLogging()
	}

	// --non-git is inherently workspace-scoped; it doesn't apply to a single repo.
	if !globals.Global {
		cwd, err := os.Getwd()
		if err == nil {
			if _, tlErr := git.TopLevel(cwd); tlErr == nil {
				fmt.Println("The --non-git flag requires workspace-wide mode. Use --global to scan the full projects directory.")
				return nil
			}
		}
	}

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
	_ = ml.LogCommand("audit --non-git", flags)

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	projectsDir := resolveProjectsDir(globals.ProjectsDir, cfg)

	fmt.Printf("Scanning %s for non-repository directories...\n", projectsDir)

	scanStart := time.Now()
	dirs, err := audit.FindNonRepoDirs(projectsDir, audit.Options{
		ExcludePatterns: cfg.ExcludePatterns,
	}, cfg.Workers)
	if err != nil {
		return fmt.Errorf("scanning for non-repo directories: %w", err)
	}
	_ = ml.LogPerf(0, int(time.Since(scanStart).Milliseconds()))

	if len(dirs) == 0 {
		fmt.Println("No non-repository directories found.")
		return nil
	}

	fmt.Printf("\n%s\n\n", bold.Sprintf("Found %d non-repository directory(ies):", len(dirs)))

	for _, d := range dirs {
		fmt.Printf("  %s\n", bold.Sprint(d.Name))
		fmt.Printf("    Path:     %s\n", d.Path)
		fmt.Printf("    Size:     %s\n", formatSize(d.Size))
		fmt.Printf("    Modified: %s\n", dim.Sprint(formatAge(d.LastModified)))
		fmt.Printf("    Files:    %d (%s)\n", d.FileCount, d.Summary)
		fmt.Println()
	}

	if globals.DryRun {
		fmt.Println(bold.Sprint("Dry run -- no changes made."))
		return nil
	}

	return promptNonGitActions(dirs, ml, ol)
}

const (
	actionKeep   = "keep"
	actionRemove = "remove"
	actionMove   = "move"
)

func promptNonGitActions(dirs []audit.NonRepoDir, ml *metrics.Logger, ol *oplog.Logger) error {
	quarantineDir, err := defaultQuarantinePath()
	if err != nil {
		return fmt.Errorf("resolving quarantine path: %w", err)
	}

	type dirAction struct {
		dir    audit.NonRepoDir
		action string
	}

	var actions []dirAction

	for _, d := range dirs {
		var action string
		label := fmt.Sprintf("%s (%s, %d files)", d.Name, formatSize(d.Size), d.FileCount)

		err := huh.NewForm(
			huh.NewGroup(
				huh.NewSelect[string]().
					Title(label).
					Options(
						huh.NewOption("Keep (do nothing)", actionKeep),
						huh.NewOption("Remove (delete permanently)", actionRemove),
						huh.NewOption("Move to quarantine", actionMove),
					).
					Value(&action),
			),
		).Run()
		if err != nil {
			return fmt.Errorf("prompt failed: %w", err)
		}

		actions = append(actions, dirAction{dir: d, action: action})

		accepted := action == actionRemove || action == actionMove
		fp := metrics.Fingerprint(d.Path)
		_ = ml.LogSuggestion("remove_non_git_dir", fp, accepted, 0)
	}

	// Execute actions.
	var removed, moved, kept int
	for _, a := range actions {
		switch a.action {
		case actionKeep:
			kept++
		case actionRemove:
			fmt.Printf("Removing %s...\n", a.dir.Path)
			if err := os.RemoveAll(a.dir.Path); err != nil {
				fmt.Printf("  %s\n", red.Sprintf("Failed to remove %s: %v", a.dir.Path, err))
				continue
			}
			_ = ol.Log(oplog.Operation{
				Type:      oplog.OpDeleteDir,
				Path:      a.dir.Path,
				SizeBytes: a.dir.Size,
			})
			fmt.Printf("  %s\n", green.Sprintf("Removed %s", a.dir.Path))
			removed++
		case actionMove:
			dest := filepath.Join(quarantineDir, a.dir.Name)
			fmt.Printf("Moving %s to %s...\n", a.dir.Path, dest)
			if err := moveToQuarantine(a.dir.Path, dest); err != nil {
				fmt.Printf("  %s\n", red.Sprintf("Failed to move %s: %v", a.dir.Path, err))
				continue
			}
			_ = ol.Log(oplog.Operation{
				Type:        oplog.OpMoveDir,
				Path:        a.dir.Path,
				Destination: dest,
				SizeBytes:   a.dir.Size,
			})
			fmt.Printf("  %s\n", yellow.Sprintf("Moved to %s", dest))
			moved++
		}
	}

	fmt.Println()
	if removed > 0 {
		fmt.Println(bold.Sprintf("Removed %d directory(ies).", removed))
	}
	if moved > 0 {
		fmt.Println(bold.Sprintf("Moved %d directory(ies) to %s.", moved, quarantineDir))
	}
	if kept > 0 {
		fmt.Println(bold.Sprintf("Kept %d directory(ies).", kept))
	}

	return nil
}

func moveToQuarantine(src, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return fmt.Errorf("creating quarantine directory: %w", err)
	}
	return os.Rename(src, dest)
}

func defaultQuarantinePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "katazuke-quarantine"), nil
}

// formatSize formats bytes into a human-readable string.
func formatSize(bytes int64) string {
	const (
		kb = 1024
		mb = kb * 1024
		gb = mb * 1024
	)

	switch {
	case bytes >= gb:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
