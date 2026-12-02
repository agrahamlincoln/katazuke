package branches_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agrahamlincoln/katazuke/internal/branches"
	"github.com/agrahamlincoln/katazuke/internal/merge"
	"github.com/agrahamlincoln/katazuke/test/helpers"
)

// addWorktree checks out branch in a new linked worktree and returns its path.
func addWorktree(t *testing.T, repo *helpers.TestRepo, branch string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), branch)
	gitRun(t, repo.Path, "worktree", "add", "-q", path, branch)
	return path
}

// mergedBranch commits on a new branch and merges it into main.
func mergedBranch(repo *helpers.TestRepo, name string) {
	repo.CreateBranch(name)
	commitOn(repo, name+".txt")
	repo.Checkout("main")
	repo.Merge(name)
}

func TestFindMerged_BranchesInWorktrees(t *testing.T) {
	repo := helpers.NewTestRepo(t, "wt-merged")
	for _, b := range []string{"clean", "dirty", "locked", "gone"} {
		mergedBranch(repo, b)
	}
	clean := addWorktree(t, repo, "clean")
	dirty := addWorktree(t, repo, "dirty")
	if err := os.WriteFile(filepath.Join(dirty, "wip.txt"), []byte("wip"), 0o600); err != nil {
		t.Fatal(err)
	}
	locked := addWorktree(t, repo, "locked")
	gitRun(t, repo.Path, "worktree", "lock", locked)
	gone := addWorktree(t, repo, "gone")
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}

	results, err := branches.FindMerged([]string{repo.Path}, merge.GitOnlyDetector(), 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range results {
		got[r.Branch] = r.Worktree
	}
	want := map[string]string{"clean": clean, "gone": ""}
	if len(got) != len(want) {
		t.Errorf("merged branches = %v, want %v", got, want)
	}
	for b, wt := range want {
		gotWT, ok := got[b]
		if !ok || !samePath(gotWT, wt) {
			t.Errorf("%s: worktree = %q (present %v), want %q", b, gotWT, ok, wt)
		}
	}
}

func TestFindStale_SkipsBranchesInWorktrees(t *testing.T) {
	repo := helpers.NewTestRepo(t, "wt-stale")
	old := time.Now().Add(-90 * 24 * time.Hour)
	for _, b := range []string{"in-use", "gone"} {
		repo.CreateBranch(b)
		repo.WriteFile(b+".txt", b)
		repo.AddFile(b + ".txt")
		repo.CommitWithDate(b, old)
		repo.Checkout("main")
	}
	addWorktree(t, repo, "in-use")
	if err := os.RemoveAll(addWorktree(t, repo, "gone")); err != nil {
		t.Fatal(err)
	}

	results, err := branches.FindStale([]string{repo.Path}, 30*24*time.Hour, merge.GitOnlyDetector(), 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Branch != "gone" {
		t.Errorf("stale = %+v, want only the branch whose worktree is gone", results)
	}
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}
