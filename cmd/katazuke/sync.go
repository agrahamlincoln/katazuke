package main

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/agrahamlincoln/katazuke/internal/config"
	ghclient "github.com/agrahamlincoln/katazuke/internal/github"
	"github.com/agrahamlincoln/katazuke/internal/merge"
	"github.com/agrahamlincoln/katazuke/internal/metrics"
	"github.com/agrahamlincoln/katazuke/internal/sync"
)

// SyncCmd handles repository synchronization.
type SyncCmd struct {
	Pattern string `name:"pattern" short:"f" help:"Filter repositories by name pattern (glob)." default:""`
}

// Run executes the sync command.
func (c *SyncCmd) Run(globals *CLI) error {
	if globals.Verbose {
		enableVerboseLogging()
	}

	ml := metrics.NewOrNil()
	defer func() { _ = ml.Close() }()
	_ = ml.LogCommand("sync", c.flags(globals))

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	repoPaths, isLocal, err := resolveRepos(globals, cfg)
	if err != nil {
		return err
	}

	if len(repoPaths) == 0 {
		fmt.Println("No repositories found.")
		return nil
	}

	if c.Pattern != "" {
		repoPaths = filterByPattern(repoPaths, c.Pattern)
		if len(repoPaths) == 0 {
			fmt.Printf("No repositories matching %q found.\n", c.Pattern)
			return nil
		}
	}

	slog.Debug("found repositories", "count", len(repoPaths))

	opts := sync.Options{
		Strategy:           cfg.Sync.Strategy,
		SkipDirty:          cfg.Sync.SkipDirty,
		AutoStash:          cfg.Sync.AutoStash,
		SwitchMergedBranch: cfg.Sync.SwitchMergedBranch,
		DryRun:             globals.DryRun,
	}

	workers := cfg.Workers
	slog.Debug("using worker pool", "workers", workers)
	printRepoCount("Syncing", len(repoPaths), isLocal, "...\n")

	gh := ghclient.NewClient(cfg.GithubToken)
	detector := merge.NewDetector(merge.RealGitChecker{}, gh)
	gitOps := sync.NewRealGitOps(detector)

	var tally syncTally
	syncStart := time.Now()

	sync.All(repoPaths, opts, gitOps, workers, func(completed, total int, r sync.Result) {
		// Clear the status line, print result, redraw status.
		fmt.Print(clearLine)
		tally.record(r)
		if remaining := total - completed; remaining > 0 {
			fmt.Printf("%s  %s %d remaining...",
				clearLine, dim.Sprintf("[%d/%d]", completed, total),
				remaining)
		}
	})

	_ = ml.LogPerf(len(repoPaths), int(time.Since(syncStart).Milliseconds()))

	// Clear final status line.
	fmt.Print(clearLine)
	fmt.Println()
	fmt.Println(bold.Sprint(tally.summary(globals.DryRun)))
	return nil
}

// Validate rejects a malformed --pattern before any repository is scanned,
// so it is not mistaken for a pattern that matches nothing.
func (c *SyncCmd) Validate() error {
	if _, err := filepath.Match(c.Pattern, ""); err != nil {
		return fmt.Errorf("invalid --pattern %q: %w", c.Pattern, err)
	}
	return nil
}

// flags lists the command-line flags in effect, for the metrics log.
func (c *SyncCmd) flags(globals *CLI) []string {
	var flags []string
	if globals.DryRun {
		flags = append(flags, "--dry-run")
	}
	if globals.Verbose {
		flags = append(flags, "--verbose")
	}
	if c.Pattern != "" {
		flags = append(flags, fmt.Sprintf("--pattern=%s", c.Pattern))
	}
	return flags
}

// syncTally counts sync results by status as they arrive.
type syncTally struct {
	synced, upToDate, switched, skipped, failed int
}

// record counts r and prints its result line. Up-to-date repos print
// nothing, to keep the output to repos that changed or need attention.
func (t *syncTally) record(r sync.Result) {
	switch r.Status {
	case sync.Synced:
		t.synced++
		if r.Message != "" {
			fmt.Printf("  %s %s: %s\n", green.Sprint("[synced]"), r.RepoName, r.Message)
		} else {
			fmt.Printf("  %s %s\n", green.Sprint("[synced]"), r.RepoName)
		}
	case sync.UpToDate:
		t.upToDate++
	case sync.Switched:
		t.switched++
		fmt.Printf("  %s %s: %s\n", green.Sprint("[switched]"), r.RepoName, r.Message)
	case sync.Skipped:
		t.skipped++
		fmt.Printf("  %s %s: %s\n", yellow.Sprint("[skip]"), r.RepoName, r.Message)
	case sync.Failed:
		t.failed++
		fmt.Printf("  %s %s: %s\n", red.Sprint("[fail]"), r.RepoName, r.Message)
	}
}

// summary returns the closing totals line.
func (t *syncTally) summary(dryRun bool) string {
	s := fmt.Sprintf("Synced %d, up-to-date %d, switched %d, skipped %d, failed %d",
		t.synced, t.upToDate, t.switched, t.skipped, t.failed)
	if dryRun {
		s += " (dry run)"
	}
	return s
}

// filterByPattern filters repository paths by matching the base name against
// a glob pattern.
func filterByPattern(repos []string, pattern string) []string {
	var filtered []string
	for _, repoPath := range repos {
		name := filepath.Base(repoPath)
		if matched, _ := filepath.Match(pattern, name); matched {
			filtered = append(filtered, repoPath)
		}
	}
	return filtered
}
