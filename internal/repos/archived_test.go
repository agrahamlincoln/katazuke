package repos_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/agrahamlincoln/katazuke/internal/repos"
)

// mockChecker implements repos.ArchiveChecker for testing.
type mockChecker struct {
	archived map[string]bool
	err      map[string]error
}

func (m *mockChecker) IsArchived(owner, repo string) (bool, error) {
	key := owner + "/" + repo
	if e, ok := m.err[key]; ok {
		return false, e
	}
	return m.archived[key], nil
}

// initRepoWithRemote creates a git repo at path with a GitHub-style origin
// URL and pushes an initial commit. It returns the bare repository that
// stands in for origin.
func initRepoWithRemote(t *testing.T, path, remoteURL string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	gitInit(t, path)
	gitRun(t, path, "remote", "add", "origin", remoteURL)
	bare := fakeSSHOrigin(t, path)
	gitRun(t, path, "commit", "--allow-empty", "-m", "initial")
	gitRun(t, path, "push", "-q", "origin", "HEAD")
	return bare
}

// fakeSSHOrigin creates a local bare repository and points the repo's ssh
// command at a script that serves it, so fetch and push against a
// git@github.com URL work offline. It returns the bare repository's path.
func fakeSSHOrigin(t *testing.T, repoPath string) string {
	t.Helper()
	dir := t.TempDir()
	bare := filepath.Join(dir, "origin.git")
	gitRun(t, dir, "init", "-q", "--bare", bare)
	script := filepath.Join(dir, "fake-ssh")
	// git runs: <ssh> [options] host "git-upload-pack 'owner/repo.git'".
	body := "#!/bin/sh\nfor last; do :; done\ncase \"$last\" in\n" +
		"git-upload-pack*) exec git-upload-pack '" + bare + "' ;;\n" +
		"git-receive-pack*) exec git-receive-pack '" + bare + "' ;;\n" +
		"esac\nexit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil { // #nosec G306 -- test script must be executable
		t.Fatal(err)
	}
	gitRun(t, repoPath, "config", "core.sshCommand", script)
	return bare
}

// initRepoNoRemote creates a git repo at path without a remote.
func initRepoNoRemote(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	gitInit(t, path)
	gitRun(t, path, "commit", "--allow-empty", "-m", "initial")
}

func gitInit(t *testing.T, path string) {
	t.Helper()
	cmd := exec.Command("git", "init")
	cmd.Dir = path
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init %s: %v\n%s", path, err, out)
	}
	gitRun(t, path, "config", "user.name", "Test User")
	gitRun(t, path, "config", "user.email", "test@example.com")
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	// #nosec G204 - git command with controlled inputs in test code
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

func TestFindArchived(t *testing.T) {
	root := t.TempDir()

	// Archived repo with clean working tree.
	archivedClean := filepath.Join(root, "archived-clean")
	initRepoWithRemote(t, archivedClean, "git@github.com:owner/archived-clean.git")

	// Archived repo with dirty working tree.
	archivedDirty := filepath.Join(root, "archived-dirty")
	initRepoWithRemote(t, archivedDirty, "git@github.com:owner/archived-dirty.git")
	if err := os.WriteFile(filepath.Join(archivedDirty, "uncommitted.txt"), []byte("dirty"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	// Non-archived repo.
	active := filepath.Join(root, "active")
	initRepoWithRemote(t, active, "git@github.com:owner/active.git")

	// Repo without remote.
	noRemote := filepath.Join(root, "no-remote")
	initRepoNoRemote(t, noRemote)

	// Non-GitHub remote.
	gitlab := filepath.Join(root, "gitlab")
	initRepoWithRemote(t, gitlab, "git@gitlab.com:owner/gitlab.git")

	checker := &mockChecker{
		archived: map[string]bool{
			"owner/archived-clean": true,
			"owner/archived-dirty": true,
			"owner/active":         false,
		},
	}

	repoPaths := []string{archivedClean, archivedDirty, active, noRemote, gitlab}
	result := repos.FindArchived(repoPaths, checker, 1, nil)

	if len(result) != 2 {
		t.Fatalf("expected 2 archived repos, got %d: %+v", len(result), result)
	}

	// Verify order matches input order.
	if result[0].Name != "archived-clean" {
		t.Errorf("expected first result to be archived-clean, got %s", result[0].Name)
	}
	if !result[0].IsClean {
		t.Error("expected archived-clean to be clean")
	}

	if result[1].Name != "archived-dirty" {
		t.Errorf("expected second result to be archived-dirty, got %s", result[1].Name)
	}
	if result[1].IsClean {
		t.Error("expected archived-dirty to be dirty")
	}
}

func TestFindArchivedAPIError(t *testing.T) {
	root := t.TempDir()

	errRepo := filepath.Join(root, "err-repo")
	initRepoWithRemote(t, errRepo, "git@github.com:owner/err-repo.git")

	checker := &mockChecker{
		archived: map[string]bool{},
		err: map[string]error{
			"owner/err-repo": fmt.Errorf("API rate limited"),
		},
	}

	result := repos.FindArchived([]string{errRepo}, checker, 1, nil)

	// API errors should be skipped gracefully.
	if len(result) != 0 {
		t.Fatalf("expected 0 results when API errors, got %d", len(result))
	}
}

func TestFindArchivedEmpty(t *testing.T) {
	checker := &mockChecker{archived: map[string]bool{}}

	result := repos.FindArchived(nil, checker, 1, nil)
	if len(result) != 0 {
		t.Fatalf("expected 0 results for empty input, got %d", len(result))
	}
}

func TestFindArchivedUnpushedWork(t *testing.T) {
	root := t.TempDir()
	newArchived := func(name string) (path, bare string) {
		path = filepath.Join(root, name)
		bare = initRepoWithRemote(t, path, "git@github.com:owner/"+name+".git")
		return path, bare
	}

	pushed, _ := newArchived("pushed")

	stashed, _ := newArchived("stashed")
	if err := os.WriteFile(filepath.Join(stashed, "wip.txt"), []byte("wip"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, stashed, "stash", "push", "-u", "-q")

	// The branch was pushed and later deleted on the remote, so only the
	// stale remote-tracking ref still contains its commit.
	stale, staleBare := newArchived("stale")
	gitRun(t, stale, "switch", "-q", "-c", "feature")
	gitRun(t, stale, "commit", "--allow-empty", "-q", "-m", "feature work")
	gitRun(t, stale, "push", "-q", "origin", "feature")
	gitRun(t, stale, "switch", "-q", "-")
	gitRun(t, staleBare, "branch", "-q", "-D", "feature")

	unreachable, _ := newArchived("unreachable")
	gitRun(t, unreachable, "config", "core.sshCommand", "false")

	checker := &mockChecker{archived: map[string]bool{
		"owner/pushed": true, "owner/stashed": true, "owner/stale": true, "owner/unreachable": true,
	}}
	result := repos.FindArchived([]string{pushed, stashed, stale, unreachable}, checker, 1, nil)
	if len(result) != 4 {
		t.Fatalf("expected 4 archived repos, got %d: %+v", len(result), result)
	}

	want := map[string][]string{
		"pushed":      nil,
		"stashed":     {"1 stash entry"},
		"stale":       {"1 commit not pushed to any remote"},
		"unreachable": {"could not fetch origin to confirm all commits are pushed"},
	}
	for _, r := range result {
		if !r.IsClean {
			t.Errorf("%s: expected a clean working tree", r.Name)
		}
		if !slices.Equal(r.Unpushed, want[r.Name]) {
			t.Errorf("%s: Unpushed = %q, want %q", r.Name, r.Unpushed, want[r.Name])
		}
		if got, wantRemovable := r.Removable(), want[r.Name] == nil; got != wantRemovable {
			t.Errorf("%s: Removable() = %v, want %v", r.Name, got, wantRemovable)
		}
	}
}
