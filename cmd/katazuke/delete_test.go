package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/agrahamlincoln/katazuke/internal/oplog"
	"github.com/agrahamlincoln/katazuke/test/helpers"
)

// progressRe matches the transient "[i/n] k remaining..." progress text.
var progressRe = regexp.MustCompile(`^\s*\[\d+/\d+\] \d+ remaining\.{3}$`)

// deleteResultLines splits deleteBranches output into its persistent lines,
// dropping progress redraws and trimming git's error text from [fail] lines
// so the test does not depend on the git version's wording.
func deleteResultLines(out string) []string {
	var lines []string
	inGitError := false
	for line := range strings.SplitSeq(strings.ReplaceAll(out, clearLine, "\n"), "\n") {
		if inGitError {
			// git's stderr spans lines; the [fail] text closes it with ")".
			inGitError = !strings.HasSuffix(line, ")")
			continue
		}
		if line == "" || progressRe.MatchString(line) {
			continue
		}
		if strings.Contains(line, "[fail]") {
			inGitError = !strings.HasSuffix(line, ")")
			line, _, _ = strings.Cut(line, " (")
		}
		lines = append(lines, line)
	}
	return lines
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...) // #nosec G204 -- test-controlled git arguments
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestDeleteBranches(t *testing.T) {
	setStdoutProfile(t, colorprofile.NoTTY)
	// Translated git messages must not change the outcome. LANGUAGE only
	// applies under a non-C locale; without one this runs in English.
	t.Setenv("LC_ALL", "en_US.UTF-8")
	t.Setenv("LANGUAGE", "de")

	repo := helpers.NewTestRepo(t, "repo")
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitIn(t, repo.Path, "init", "--bare", bare)
	repo.AddRemote("origin", bare)
	repo.Push("origin", "main")

	// merged: merged into main and pushed, so -d works and the remote exists.
	repo.CreateBranch("merged")
	repo.WriteFile("m.txt", "m")
	repo.AddFile("m.txt")
	repo.Commit("merged work")
	repo.Push("origin", "merged")
	repo.Checkout("main")
	repo.Merge("merged")

	// squashed: unmerged, needs -D; its remote must not be touched.
	repo.CreateBranch("squashed")
	repo.WriteFile("s.txt", "s")
	repo.AddFile("s.txt")
	repo.Commit("squashed work")
	repo.Push("origin", "squashed")
	repo.Checkout("main")

	// unmerged: -d refuses it, so the local delete fails.
	repo.CreateBranch("unmerged")
	repo.WriteFile("u.txt", "u")
	repo.AddFile("u.txt")
	repo.Commit("unmerged work")
	repo.Checkout("main")

	// gone-remote: merged locally but never pushed, so the remote delete
	// reports "remote ref does not exist".
	repo.CreateBranch("gone-remote")
	repo.Checkout("main")

	toDelete := []branchToDelete{
		{repoPath: repo.Path, repoName: "repo", branch: "merged", hasRemote: true, canDeleteRemote: true},
		{repoPath: repo.Path, repoName: "repo", branch: "squashed", hasRemote: true, forceLocal: true},
		{repoPath: repo.Path, repoName: "repo", branch: "unmerged", hasRemote: true, canDeleteRemote: true},
		{repoPath: repo.Path, repoName: "repo", branch: "gone-remote", hasRemote: true, canDeleteRemote: true},
		{repoPath: repo.Path, repoName: "repo", branch: "missing"},
	}

	logDir := t.TempDir()
	ol, err := oplog.NewWithDir(logDir)
	if err != nil {
		t.Fatal(err)
	}

	var runErr error
	out := captureStdout(t, func() { runErr = deleteBranches(toDelete, true, ol) })
	if err = ol.Close(); err != nil {
		t.Fatal(err)
	}

	wantLines := []string{
		"  [deleted] repo: merged",
		"  [deleted] repo: merged (remote)",
		"  [deleted] repo: squashed",
		"  [fail] repo: unmerged",
		"  [deleted] repo: gone-remote",
		"  [skip] repo: gone-remote (remote already deleted)",
		"  [fail] repo: missing",
		"Deleted 3 branch(es).",
		"Deleted 1 remote branch(es).",
	}
	if got := deleteResultLines(out); !slices.Equal(got, wantLines) {
		t.Errorf("output lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantLines, "\n"))
	}

	wantErr := "failed to delete 2 local branch(es): repo: unmerged, repo: missing"
	if runErr == nil || runErr.Error() != wantErr {
		t.Errorf("error = %v, want %q", runErr, wantErr)
	}

	if got, want := repo.Branches(), []string{"main", "unmerged"}; !slices.Equal(got, want) {
		t.Errorf("local branches = %v, want %v", got, want)
	}
	if got, want := branchNames(t, bare), []string{"main", "squashed"}; !slices.Equal(got, want) {
		t.Errorf("remote branches = %v, want %v", got, want)
	}

	wantOps := []loggedDelete{
		{Branch: "merged", DeletedRemote: true},
		{Branch: "squashed", WasForce: true},
		{Branch: "gone-remote"},
	}
	if ops := readDeleteOps(t, logDir); !slices.Equal(ops, wantOps) {
		t.Errorf("oplog = %+v, want %+v", ops, wantOps)
	}
}

// branchNames lists the branches of the repository at dir.
func branchNames(t *testing.T, dir string) []string {
	t.Helper()
	cmd := exec.Command("git", "branch", "--format=%(refname:short)")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(out))
}

// loggedDelete is the part of an oplog delete entry the test checks.
type loggedDelete struct {
	Branch        string `json:"branch"`
	CommitSHA     string `json:"commit_sha"`
	WasForce      bool   `json:"was_force"`
	DeletedRemote bool   `json:"deleted_remote"`
}

// readDeleteOps reads the oplog in dir, checks each entry carries a full
// commit SHA, and returns the entries with the SHA cleared.
func readDeleteOps(t *testing.T, dir string) []loggedDelete {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("oplog files = %v (err %v), want 1", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var ops []loggedDelete
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var op loggedDelete
		if err := json.Unmarshal([]byte(line), &op); err != nil {
			t.Fatal(err)
		}
		if len(op.CommitSHA) != 40 {
			t.Errorf("%s: CommitSHA %q, want a full SHA", op.Branch, op.CommitSHA)
		}
		op.CommitSHA = ""
		ops = append(ops, op)
	}
	return ops
}

func TestDeleteBranchesWithWorktrees(t *testing.T) {
	setStdoutProfile(t, colorprofile.NoTTY)
	repo := helpers.NewTestRepo(t, "repo")
	wtDir := t.TempDir()
	for _, b := range []string{"in-worktree", "gone-worktree", "changed-since-scan"} {
		repo.CreateBranch(b)
		repo.Checkout("main")
		gitIn(t, repo.Path, "worktree", "add", "-q", filepath.Join(wtDir, b), b)
	}
	if err := os.RemoveAll(filepath.Join(wtDir, "gone-worktree")); err != nil {
		t.Fatal(err)
	}
	// Work appears after the scan offered the worktree for removal.
	if err := os.WriteFile(filepath.Join(wtDir, "changed-since-scan", "new.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	toDelete := []branchToDelete{
		{repoPath: repo.Path, repoName: "repo", branch: "in-worktree", worktree: filepath.Join(wtDir, "in-worktree")},
		{repoPath: repo.Path, repoName: "repo", branch: "gone-worktree"},
		{repoPath: repo.Path, repoName: "repo", branch: "changed-since-scan", worktree: filepath.Join(wtDir, "changed-since-scan")},
	}
	var runErr error
	out := captureStdout(t, func() { runErr = deleteBranches(toDelete, false, nil) })

	wantLines := []string{
		"  [deleted] repo: in-worktree (and its worktree)",
		"  [deleted] repo: gone-worktree",
		"  [fail] repo: changed-since-scan",
		"Deleted 2 branch(es).",
	}
	if got := deleteResultLines(out); !slices.Equal(got, wantLines) {
		t.Errorf("output lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantLines, "\n"))
	}
	if runErr == nil {
		t.Error("expected an error for the branch whose worktree changed")
	}
	if got, want := repo.Branches(), []string{"changed-since-scan", "main"}; !slices.Equal(got, want) {
		t.Errorf("branches = %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(wtDir, "changed-since-scan", "new.txt")); err != nil {
		t.Errorf("work in the changed worktree must survive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wtDir, "in-worktree")); !os.IsNotExist(err) {
		t.Errorf("removed worktree directory still exists: %v", err)
	}
}
