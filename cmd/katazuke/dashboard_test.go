package main

import (
	"io"
	"os"
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/agrahamlincoln/katazuke/internal/audit"
)

// captureStdout returns everything fn writes to os.Stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	done := make(chan []byte)
	go func() {
		b, _ := io.ReadAll(r)
		done <- b
	}()
	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return string(<-done)
}

func TestPrintDashboard_AllSections(t *testing.T) {
	setStdoutProfile(t, colorprofile.NoTTY)

	r := audit.DashboardResult{
		RepoHealth: audit.RepoHealthSummary{
			CleanUpToDate:      1,
			NeedsManualFix:     2,
			UncommittedChanges: 2,
			OnNonDefaultBranch: 3,
			BehindRemote:       2,
		},
		HealthDetails: []audit.RepoHealth{
			{Path: "/p/zeta", ConflictState: "rebase"},
			{Path: "/p/alpha", ConflictState: "merge"},
			{Path: "/p/dirty-b", IsClean: false, OnDefaultBranch: true},
			{Path: "/p/dirty-a", IsClean: false, OnDefaultBranch: true, BehindRemote: 1},
			{Path: "/p/nd-c", IsClean: true, CurrentBranch: "graham/feat"},
			{Path: "/p/nd-b", IsClean: true, CurrentBranch: "graham/done", IsMergedBranch: true},
			{Path: "/p/nd-a", IsClean: true, CurrentBranch: ""},
			{Path: "/p/behind-one", IsClean: true, OnDefaultBranch: true, BehindRemote: 1},
			{Path: "/p/behind-five", IsClean: true, OnDefaultBranch: true, BehindRemote: 5},
			{Path: "/p/clean", IsClean: true, OnDefaultBranch: true},
		},
		Branches: audit.BranchSummary{
			MergedBranches: 4, MergedRepos: 2,
			MergedByRepo:  []audit.RepoBranchCount{{RepoName: "api", Count: 3}, {RepoName: "web", Count: 1}},
			StaleBranches: 1, StaleRepos: 1,
			StaleByRepo: []audit.RepoBranchCount{{RepoName: "cli", Count: 1}},
		},
		NonGitDirs: []audit.NonRepoDir{{Name: "scratch", Size: 2048, FileCount: 7}},
		Worktrees: []audit.WorktreeWork{
			{Repo: "api", RepoPath: "/p/api", Path: "/p/api/.wt/fix", Branch: "fix", Uncommitted: 2},
			{Repo: "web", RepoPath: "/p/web", Path: "/tmp/web-spike", Unpushed: 1, Uncommitted: 1,
				Locked: true, LockReason: "busy elsewhere"},
			{Repo: "cli", RepoPath: "/p/cli", Path: "/p/cli-wt", Branch: "try", Unpushed: 3, Locked: true},
		},
		StaleDays: 45,
	}

	want := `
Repository Health:
  ok   1 clean and up-to-date
  !!   2 needs manual fix
         alpha (mid-merge)
         zeta (mid-rebase)
  !!   2 behind remote         (run: katazuke sync)
         behind-five (5 commits behind)
         behind-one (1 commit behind)
  !!   2 uncommitted changes
         dirty-a (also 1 commit behind)
         dirty-b
  !!   3 on non-default branch
         nd-a (detached HEAD)
         nd-b (graham/done, merged)
         nd-c (graham/feat)

Branch Cleanup:
  !!   4 merged branches across 2 repos   (run: katazuke branches --merged)
         api (3 branches)
         web (1 branch)
  !!   1 stale branches across 1 repos    (run: katazuke branches --stale --stale-days=45)
         cli (1 branch)

Non-Git Directories (1 found):
  scratch                2.0 KB  7 files
  (run: katazuke audit --non-git for details)

Worktrees:
  !!   3 hold work found nowhere else
         api: .wt/fix (fix): 2 uncommitted files
         web: /tmp/web-spike (detached): 1 uncommitted file, 1 unpushed commit, locked: busy elsewhere
         cli: /p/cli-wt (try): 3 unpushed commits, locked

8 actionable items found.
`
	if got := captureStdout(t, func() { printDashboard(r) }); got != want {
		t.Errorf("printDashboard output mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestPrintDashboard_SummaryLine(t *testing.T) {
	setStdoutProfile(t, colorprofile.NoTTY)

	tests := []struct {
		name string
		r    audit.DashboardResult
		want string
	}{
		{
			name: "clean workspace",
			r:    audit.DashboardResult{RepoHealth: audit.RepoHealthSummary{CleanUpToDate: 3}},
			want: "\nRepository Health:\n  ok   3 clean and up-to-date\n\nWorkspace is clean.\n",
		},
		{
			name: "one actionable item",
			r: audit.DashboardResult{
				RepoHealth:    audit.RepoHealthSummary{BehindRemote: 1},
				HealthDetails: []audit.RepoHealth{{Path: "/p/x", IsClean: true, OnDefaultBranch: true, BehindRemote: 2}},
			},
			want: "\nRepository Health:\n  ok   0 clean and up-to-date\n" +
				"  !!   1 behind remote         (run: katazuke sync)\n" +
				"         x (2 commits behind)\n\n1 actionable item found.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := captureStdout(t, func() { printDashboard(tt.r) }); got != tt.want {
				t.Errorf("output mismatch\n--- got ---\n%q\n--- want ---\n%q", got, tt.want)
			}
		})
	}
}
