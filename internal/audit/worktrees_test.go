package audit_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/agrahamlincoln/katazuke/internal/audit"
	"github.com/agrahamlincoln/katazuke/test/helpers"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...) // #nosec G204 -- test-controlled git arguments
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestFindWorktreeWork(t *testing.T) {
	repo := helpers.NewTestRepo(t, "repo")
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitIn(t, repo.Path, "init", "-q", "--bare", "-b", "main", bare)
	repo.AddRemote("origin", bare)
	repo.Push("origin", "main")
	dir := t.TempDir()
	add := func(name string, args ...string) string {
		path := filepath.Join(dir, name)
		gitIn(t, repo.Path, append([]string{"worktree", "add", "-q", path}, args...)...)
		return path
	}

	// Nothing to lose: fresh branch, and a pushed branch.
	add("empty", "-b", "empty")
	pushed := add("pushed", "-b", "pushed")
	gitIn(t, pushed, "commit", "-q", "--allow-empty", "-m", "pushed work")
	gitIn(t, pushed, "push", "-q", "origin", "pushed")
	// Merged into main locally, so main holds the work.
	merged := add("merged", "-b", "merged")
	gitIn(t, merged, "commit", "-q", "--allow-empty", "-m", "merged work")
	gitIn(t, repo.Path, "merge", "-q", "merged")

	// Merged into another local branch, which holds the work.
	feature := add("feature", "-b", "feature")
	gitIn(t, feature, "commit", "-q", "--allow-empty", "-m", "feature work")
	sub := add("sub", "-b", "sub", "feature")
	gitIn(t, sub, "commit", "-q", "--allow-empty", "-m", "sub work")
	gitIn(t, feature, "merge", "-q", "sub")

	// Work that exists only in its worktree.
	dirty := add("dirty", "-b", "dirty")
	for _, f := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(dirty, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ahead := add("ahead", "-b", "ahead")
	gitIn(t, ahead, "commit", "-q", "--allow-empty", "-m", "one")
	gitIn(t, ahead, "commit", "-q", "--allow-empty", "-m", "two")
	gitIn(t, repo.Path, "worktree", "lock", "--reason", "busy elsewhere", ahead)
	detached := add("detached", "--detach")
	gitIn(t, detached, "commit", "-q", "--allow-empty", "-m", "detached work")

	// Missing directory: nothing left to lose.
	gone := add("gone", "-b", "gone")
	gitIn(t, gone, "commit", "-q", "--allow-empty", "-m", "gone work")
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}

	got := audit.FindWorktreeWork([]string{repo.Path}, 1)
	for i := range got {
		got[i].Path = filepath.Base(got[i].Path)
		got[i].RepoPath = ""
	}
	want := []audit.WorktreeWork{
		{Repo: "repo", Path: "ahead", Branch: "ahead", Unpushed: 2, Locked: true, LockReason: "busy elsewhere"},
		{Repo: "repo", Path: "detached", Unpushed: 1},
		{Repo: "repo", Path: "dirty", Branch: "dirty", Uncommitted: 2},
	}
	if !slices.Equal(got, want) {
		t.Errorf("FindWorktreeWork:\n got %+v\nwant %+v", got, want)
	}
}
