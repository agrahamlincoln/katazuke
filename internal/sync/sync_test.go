package sync

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	gosync "sync"

	"github.com/agrahamlincoln/katazuke/pkg/git"
)

// mockGitOps implements GitOps for testing.
type mockGitOps struct {
	mu gosync.Mutex

	fetchErr         error
	isClean          bool
	isCleanErr       error
	currentBranch    string
	currentBrErr     error
	defaultBranch    string
	defaultBrErr     error
	hasRemote        bool
	pullErr          error
	isMerged         bool
	isMergedErr      error
	checkoutErr      error
	mergeBase        string
	mergeBaseErr     error
	mergeTreeOut     string
	mergeTreeConfl   bool
	mergeTreeErr     error
	stashPushCreated bool
	stashPushErr     error
	stashPopErr      error
	stashCreateOut   string
	stashCreateErr   error
	wouldConflict    bool
	wouldConflictErr error
	resetMergeErr    error
	rebaseAbortErr   error
	mergeAbortErr    error
	revListCount     int
	revListCountErr  error
	worktrees        []git.Worktree
	worktreesErr     error
	cleanByPath      map[string]bool

	// Track calls for verification.
	fetchCalls        []string
	pullCalls         []string
	revListCountCalls []string
	isMergedCalls     []string
	checkoutCalls     []string
	stashPushCalls    []string
	stashPopCalls     int
	wouldConflictArgs []string
	resetMergeCalls   int
	rebaseAbortCalls  int
	mergeAbortCalls   int
	pullPaths         []string
	pruneCalls        int
}

func (m *mockGitOps) Fetch(repoPath, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fetchCalls = append(m.fetchCalls, repoPath)
	return m.fetchErr
}

func (m *mockGitOps) IsClean(path string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if clean, ok := m.cleanByPath[path]; ok {
		return clean, nil
	}
	return m.isClean, m.isCleanErr
}

func (m *mockGitOps) CurrentBranch(_ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.currentBranch, m.currentBrErr
}

func (m *mockGitOps) DefaultBranch(_ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.defaultBranch, m.defaultBrErr
}

func (m *mockGitOps) HasRemote(_, _ string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hasRemote
}

func (m *mockGitOps) Pull(path, strategy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pullCalls = append(m.pullCalls, strategy)
	m.pullPaths = append(m.pullPaths, path)
	return m.pullErr
}

func (m *mockGitOps) IsMerged(_, branch, base string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.isMergedCalls = append(m.isMergedCalls, branch+":"+base)
	return m.isMerged, m.isMergedErr
}

func (m *mockGitOps) Checkout(_, branch string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.checkoutCalls = append(m.checkoutCalls, branch)
	return m.checkoutErr
}

func (m *mockGitOps) MergeBase(_, _, _ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mergeBase, m.mergeBaseErr
}

func (m *mockGitOps) MergeTree(_, _, _, _ string) (mergeOutput string, conflicted bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mergeTreeOut, m.mergeTreeConfl, m.mergeTreeErr
}

func (m *mockGitOps) StashPush(_, message string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stashPushCalls = append(m.stashPushCalls, message)
	return m.stashPushCreated, m.stashPushErr
}

func (m *mockGitOps) StashCreate(_ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stashCreateOut, m.stashCreateErr
}

func (m *mockGitOps) WouldConflict(_, ours, theirs string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wouldConflictArgs = append(m.wouldConflictArgs, ours+" "+theirs)
	return m.wouldConflict, m.wouldConflictErr
}

func (m *mockGitOps) ResetMerge(_ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resetMergeCalls++
	return m.resetMergeErr
}

func (m *mockGitOps) StashPop(_ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stashPopCalls++
	return m.stashPopErr
}

func (m *mockGitOps) RebaseAbort(_ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rebaseAbortCalls++
	return m.rebaseAbortErr
}

func (m *mockGitOps) MergeAbort(_ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mergeAbortCalls++
	return m.mergeAbortErr
}

func (m *mockGitOps) RevListCount(_, spec string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revListCountCalls = append(m.revListCountCalls, spec)
	return m.revListCount, m.revListCountErr
}

func (m *mockGitOps) Worktrees(_ string) ([]git.Worktree, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.worktrees, m.worktreesErr
}

func (m *mockGitOps) PruneWorktrees(_ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneCalls++
	m.worktrees = slices.DeleteFunc(m.worktrees, func(w git.Worktree) bool { return w.Prunable })
	return nil
}

func defaultMock() *mockGitOps {
	return &mockGitOps{
		hasRemote:        true,
		isClean:          true,
		currentBranch:    "main",
		defaultBranch:    "main",
		mergeBase:        "abc123",
		stashPushCreated: true,
		stashCreateOut:   "stash123",
		revListCount:     1,
	}
}

func TestAll_CleanRepo(t *testing.T) {
	mock := defaultMock()
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	r := results[0]
	if r.Status != Synced {
		t.Errorf("expected Synced, got %s: %s", r.Status, r.Message)
	}
	if len(mock.fetchCalls) != 1 {
		t.Errorf("expected 1 fetch call, got %d", len(mock.fetchCalls))
	}
	if len(mock.pullCalls) != 1 || mock.pullCalls[0] != "rebase" {
		t.Errorf("expected pull with rebase, got %v", mock.pullCalls)
	}
}

func TestAll_NoRemote(t *testing.T) {
	mock := defaultMock()
	mock.hasRemote = false
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/local-only"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
	if len(mock.fetchCalls) != 0 {
		t.Error("should not have fetched when no remote")
	}
}

func TestAll_FetchFails(t *testing.T) {
	mock := defaultMock()
	mock.fetchErr = fmt.Errorf("network error")
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_NotOnDefaultBranch(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/work"
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_DirtySkipDirty(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	opts := Options{Strategy: "rebase", SkipDirty: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_DirtyAutoStashDisabled(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	opts := Options{Strategy: "rebase", AutoStash: false}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_DirtyAutoStashSuccess(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	opts := Options{Strategy: "rebase", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Synced {
		t.Errorf("expected Synced, got %s: %s", r.Status, r.Message)
	}
	if len(mock.stashPushCalls) != 1 {
		t.Error("expected stash push to be called")
	}
	if mock.stashPopCalls != 1 {
		t.Error("expected stash pop to be called")
	}
}

func TestAll_DirtyAutoStashConflict(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = true
	opts := Options{Strategy: "rebase", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
	if len(mock.stashPushCalls) != 0 {
		t.Error("should not stash when conflicts detected")
	}
}

func TestAll_DirtyStashPopFails(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	mock.stashPopErr = fmt.Errorf("conflict on pop")
	opts := Options{Strategy: "rebase", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
	// A conflicted pop must not leave the repo with unmerged files.
	if mock.resetMergeCalls != 1 {
		t.Errorf("expected reset --merge after failed pop, got %d calls", mock.resetMergeCalls)
	}
	if !strings.Contains(r.Message, "git stash pop") {
		t.Errorf("message should tell the user how to get their changes back: %q", r.Message)
	}
}

func TestAll_PullFails(t *testing.T) {
	mock := defaultMock()
	mock.pullErr = fmt.Errorf("diverged")
	opts := Options{Strategy: "ff-only"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_DryRun_Clean(t *testing.T) {
	mock := defaultMock()
	opts := Options{Strategy: "rebase", DryRun: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped for dry run, got %s: %s", r.Status, r.Message)
	}
	if len(mock.pullCalls) != 0 {
		t.Error("should not pull during dry run")
	}
}

func TestAll_DryRun_Dirty(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	opts := Options{Strategy: "rebase", AutoStash: true, DryRun: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped for dry run, got %s: %s", r.Status, r.Message)
	}
	if len(mock.stashPushCalls) != 0 {
		t.Error("should not stash during dry run")
	}
}

func TestAll_MultipleRepos(t *testing.T) {
	mock := defaultMock()
	opts := Options{Strategy: "rebase"}

	repos := []string{"/repos/a", "/repos/b", "/repos/c"}
	results := All(repos, opts, mock, 1, nil)

	if len(results) != 3 {
		t.Fatalf("expected 3 results, got %d", len(results))
	}
	for i, r := range results {
		if r.Status != Synced {
			t.Errorf("repo %d: expected Synced, got %s: %s", i, r.Status, r.Message)
		}
	}
}

func TestAll_RepoName(t *testing.T) {
	mock := defaultMock()
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/home/user/projects/my-repo"}, opts, mock, 1, nil)

	if results[0].RepoName != "my-repo" {
		t.Errorf("expected repo name 'my-repo', got %q", results[0].RepoName)
	}
}

func TestAll_DirtyPullFailsAfterStash_RebaseAbort(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	mock.pullErr = fmt.Errorf("pull failed")
	opts := Options{Strategy: "rebase", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
	if len(mock.stashPushCalls) != 1 {
		t.Error("expected stash push to be called")
	}
	// The aborted pull leaves HEAD where it was, so popping restores the
	// working tree instead of leaving the user's edits in the stash.
	if mock.stashPopCalls != 1 {
		t.Errorf("expected stash pop to restore local changes, got %d pops", mock.stashPopCalls)
	}
	if !strings.Contains(r.Message, "local changes restored") {
		t.Errorf("message should say local changes were restored: %q", r.Message)
	}
	// Rebase --abort should be called to undo partial pull.
	if mock.rebaseAbortCalls != 1 {
		t.Errorf("expected 1 rebase abort call, got %d", mock.rebaseAbortCalls)
	}
	if mock.mergeAbortCalls != 0 {
		t.Error("should not call merge abort for rebase strategy")
	}
}

func TestAll_DirtyPullFailsAfterStash_MergeAbort(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	mock.pullErr = fmt.Errorf("pull failed")
	opts := Options{Strategy: "merge", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
	// Merge --abort should be called for merge strategy.
	if mock.mergeAbortCalls != 1 {
		t.Errorf("expected 1 merge abort call, got %d", mock.mergeAbortCalls)
	}
	if mock.rebaseAbortCalls != 0 {
		t.Error("should not call rebase abort for merge strategy")
	}
}

func TestAll_DirtyPullFailsAfterStash_FFOnlyAbort(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	mock.pullErr = fmt.Errorf("not fast-forward")
	opts := Options{Strategy: "ff-only", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
	// ff-only uses merge under the hood, so merge --abort should be called.
	if mock.mergeAbortCalls != 1 {
		t.Errorf("expected 1 merge abort call, got %d", mock.mergeAbortCalls)
	}
}

func TestAll_ParallelMultipleRepos(t *testing.T) {
	mock := defaultMock()
	opts := Options{Strategy: "rebase"}

	repos := make([]string, 10)
	for i := range repos {
		repos[i] = fmt.Sprintf("/repos/project-%d", i)
	}

	var callbackCount atomic.Int32
	results := All(repos, opts, mock, 4, func(_, total int, _ Result) {
		callbackCount.Add(1)
		if total != 10 {
			t.Errorf("expected total=10, got %d", total)
		}
	})

	if len(results) != 10 {
		t.Fatalf("expected 10 results, got %d", len(results))
	}
	if callbackCount.Load() != 10 {
		t.Errorf("expected 10 callbacks, got %d", callbackCount.Load())
	}
	for _, r := range results {
		if r.Status != Synced {
			t.Errorf("repo %s: expected Synced, got %s: %s", r.RepoName, r.Status, r.Message)
		}
	}
}

func TestAll_ResultCallback(t *testing.T) {
	mock := defaultMock()
	opts := Options{Strategy: "rebase"}

	var callbackResults []Result
	All([]string{"/repos/a", "/repos/b"}, opts, mock, 1, func(_, total int, r Result) {
		callbackResults = append(callbackResults, r)
		if total != 2 {
			t.Errorf("expected total=2, got %d", total)
		}
	})

	if len(callbackResults) != 2 {
		t.Fatalf("expected 2 callback results, got %d", len(callbackResults))
	}
}

func TestAll_MergedBranchAutoSwitch(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/done"
	mock.isMerged = true
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Switched {
		t.Errorf("expected Switched, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 1 || mock.checkoutCalls[0] != "main" {
		t.Errorf("expected checkout to main, got %v", mock.checkoutCalls)
	}
	if len(mock.pullCalls) != 1 {
		t.Errorf("expected 1 pull call after switch, got %d", len(mock.pullCalls))
	}
}

func TestAll_MergedBranchAutoSwitchDisabled(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/done"
	mock.isMerged = true
	opts := Options{Strategy: "rebase", SwitchMergedBranch: false}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 0 {
		t.Error("should not checkout when auto-switch disabled")
	}
	// Message should indicate branch is merged and safe to switch.
	if !strings.Contains(r.Message, "merged") || !strings.Contains(r.Message, "safe to switch") {
		t.Errorf("expected message about merged branch safe to switch, got %q", r.Message)
	}
}

func TestAll_MergedBranchDirtyWorkingTree(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/done"
	mock.isMerged = true
	mock.isClean = false
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 0 {
		t.Error("should not checkout when working tree is dirty")
	}
}

func TestAll_NotOnDefaultBranchNotMerged(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/wip"
	mock.isMerged = false
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 0 {
		t.Error("should not checkout when branch is not merged")
	}
}

func TestAll_MergedBranchDryRun(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/done"
	mock.isMerged = true
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true, DryRun: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped for dry run, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 0 {
		t.Error("should not checkout during dry run")
	}
}

func TestAll_MergedBranchCheckoutFails(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/done"
	mock.isMerged = true
	mock.checkoutErr = fmt.Errorf("checkout failed")
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_MergedBranchSwitchThenPullFails(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/done"
	mock.isMerged = true
	mock.pullErr = fmt.Errorf("pull failed")
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed when pull fails after switch, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 1 {
		t.Errorf("expected 1 checkout call, got %d", len(mock.checkoutCalls))
	}
}

func TestAll_DetachedHEAD_CleanCheckoutAndSync(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = ""
	mock.isClean = true
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Switched {
		t.Errorf("expected Switched, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 1 || mock.checkoutCalls[0] != "main" {
		t.Errorf("expected checkout to main, got %v", mock.checkoutCalls)
	}
	if len(mock.pullCalls) != 1 {
		t.Errorf("expected 1 pull call, got %d", len(mock.pullCalls))
	}
	if !strings.Contains(r.Message, "detached HEAD") {
		t.Errorf("expected message to mention detached HEAD, got %q", r.Message)
	}
}

func TestAll_DetachedHEAD_DirtySkip(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = ""
	mock.isClean = false
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 0 {
		t.Error("should not checkout when working tree is dirty")
	}
}

func TestAll_DetachedHEAD_DryRun(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = ""
	mock.isClean = true
	opts := Options{Strategy: "rebase", DryRun: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped for dry run, got %s: %s", r.Status, r.Message)
	}
	if len(mock.checkoutCalls) != 0 {
		t.Error("should not checkout during dry run")
	}
	if len(mock.pullCalls) != 0 {
		t.Error("should not pull during dry run")
	}
}

func TestAll_DetachedHEAD_CheckoutFails(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = ""
	mock.isClean = true
	mock.checkoutErr = fmt.Errorf("checkout failed")
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_DetachedHEAD_PullFails(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = ""
	mock.isClean = true
	mock.pullErr = fmt.Errorf("pull failed")
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Failed {
		t.Errorf("expected Failed, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_DetachedHEAD_DoesNotCallIsMerged(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = ""
	mock.isClean = true
	opts := Options{Strategy: "rebase"}

	All([]string{"/repos/project"}, opts, mock, 1, nil)

	if len(mock.isMergedCalls) != 0 {
		t.Errorf("expected no IsMerged calls for detached HEAD, got %v", mock.isMergedCalls)
	}
}

func TestAll_DirtyAutoStashNothingStashed(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	mock.stashPushCreated = false
	opts := Options{Strategy: "rebase", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Synced {
		t.Errorf("expected Synced, got %s: %s", r.Status, r.Message)
	}
	if len(mock.stashPushCalls) != 1 {
		t.Error("expected stash push to be called")
	}
	if mock.stashPopCalls != 0 {
		t.Error("should not pop stash when nothing was stashed")
	}
}

func TestAll_UpToDate(t *testing.T) {
	mock := defaultMock()
	mock.revListCount = 0
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != UpToDate {
		t.Errorf("expected UpToDate, got %s: %s", r.Status, r.Message)
	}
	if len(mock.pullCalls) != 0 {
		t.Error("should not pull when already up-to-date")
	}
}

func TestAll_UpToDate_Dirty(t *testing.T) {
	mock := defaultMock()
	mock.revListCount = 0
	mock.isClean = false
	mock.mergeTreeConfl = false
	opts := Options{Strategy: "rebase", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != UpToDate {
		t.Errorf("expected UpToDate, got %s: %s", r.Status, r.Message)
	}
	if len(mock.stashPushCalls) != 0 {
		t.Error("should not stash when already up-to-date")
	}
	if len(mock.pullCalls) != 0 {
		t.Error("should not pull when already up-to-date")
	}
}

func TestAll_PullWithCommitCount(t *testing.T) {
	mock := defaultMock()
	mock.revListCount = 3
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Synced {
		t.Errorf("expected Synced, got %s: %s", r.Status, r.Message)
	}
	if r.CommitsPulled != 3 {
		t.Errorf("expected CommitsPulled=3, got %d", r.CommitsPulled)
	}
	if !strings.Contains(r.Message, "3 commits") {
		t.Errorf("expected message to contain '3 commits', got %q", r.Message)
	}
}

func TestAll_PullWithSingleCommit(t *testing.T) {
	mock := defaultMock()
	mock.revListCount = 1
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Synced {
		t.Errorf("expected Synced, got %s: %s", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "1 commit") {
		t.Errorf("expected message to contain '1 commit', got %q", r.Message)
	}
	if strings.Contains(r.Message, "commits") {
		t.Errorf("expected singular 'commit', got %q", r.Message)
	}
}

func TestAll_RevListCountFails(t *testing.T) {
	mock := defaultMock()
	mock.revListCountErr = fmt.Errorf("rev-list failed")
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Synced {
		t.Errorf("expected Synced (graceful degradation), got %s: %s", r.Status, r.Message)
	}
	if len(mock.pullCalls) != 1 {
		t.Errorf("expected pull to still happen, got %d calls", len(mock.pullCalls))
	}
	if r.CommitsPulled != 0 {
		t.Errorf("expected CommitsPulled=0 when count fails, got %d", r.CommitsPulled)
	}
	if r.Message != "pulled successfully" {
		t.Errorf("expected fallback message, got %q", r.Message)
	}
}

func TestAll_RevListCountFails_Dirty(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	mock.revListCountErr = fmt.Errorf("rev-list failed")
	opts := Options{Strategy: "rebase", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Synced {
		t.Errorf("expected Synced (graceful degradation), got %s: %s", r.Status, r.Message)
	}
	if len(mock.pullCalls) != 1 {
		t.Errorf("expected pull to still happen, got %d calls", len(mock.pullCalls))
	}
	if r.Message != "pulled with auto-stash" {
		t.Errorf("expected fallback message, got %q", r.Message)
	}
}

func TestAll_SwitchedWithCommitCount(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/done"
	mock.isMerged = true
	mock.revListCount = 3
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Switched {
		t.Errorf("expected Switched, got %s: %s", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "3 commits") {
		t.Errorf("expected message to contain '3 commits', got %q", r.Message)
	}
}

func TestAll_SwitchedUpToDate(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = "feature/done"
	mock.isMerged = true
	mock.revListCount = 0
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Switched {
		t.Errorf("expected Switched, got %s: %s", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "up-to-date") {
		t.Errorf("expected message to contain 'up-to-date', got %q", r.Message)
	}
	if len(mock.pullCalls) != 0 {
		t.Error("should not pull when already up-to-date")
	}
}

func TestAll_DetachedHEAD_SwitchedUpToDate(t *testing.T) {
	mock := defaultMock()
	mock.currentBranch = ""
	mock.isClean = true
	mock.revListCount = 0
	opts := Options{Strategy: "rebase"}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Switched {
		t.Errorf("expected Switched, got %s: %s", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "up-to-date") {
		t.Errorf("expected message to contain 'up-to-date', got %q", r.Message)
	}
	if !strings.Contains(r.Message, "detached HEAD") {
		t.Errorf("expected message to mention detached HEAD, got %q", r.Message)
	}
	if len(mock.pullCalls) != 0 {
		t.Error("should not pull when already up-to-date")
	}
}

func TestAll_DirtyAutoStashWithCommitCount(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.mergeTreeConfl = false
	mock.revListCount = 5
	opts := Options{Strategy: "rebase", AutoStash: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Synced {
		t.Errorf("expected Synced, got %s: %s", r.Status, r.Message)
	}
	if r.CommitsPulled != 5 {
		t.Errorf("expected CommitsPulled=5, got %d", r.CommitsPulled)
	}
	if !strings.Contains(r.Message, "5 commits") {
		t.Errorf("expected message to contain '5 commits', got %q", r.Message)
	}
	if !strings.Contains(r.Message, "auto-stash") {
		t.Errorf("expected message to contain 'auto-stash', got %q", r.Message)
	}
}

func TestAll_DryRun_CleanWithBehindCount(t *testing.T) {
	mock := defaultMock()
	mock.revListCount = 3
	opts := Options{Strategy: "rebase", DryRun: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != Skipped {
		t.Errorf("expected Skipped for dry run, got %s: %s", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "3 commits behind") {
		t.Errorf("expected message to contain '3 commits behind', got %q", r.Message)
	}
	if len(mock.pullCalls) != 0 {
		t.Error("should not pull during dry run")
	}
}

func TestAll_DryRun_UpToDate(t *testing.T) {
	mock := defaultMock()
	mock.revListCount = 0
	opts := Options{Strategy: "rebase", DryRun: true}

	results := All([]string{"/repos/project"}, opts, mock, 1, nil)

	r := results[0]
	if r.Status != UpToDate {
		t.Errorf("expected UpToDate even in dry run, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_DirtyLocalChangesConflictWithUpstream(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.wouldConflict = true
	opts := Options{Strategy: "rebase", AutoStash: true}

	r := All([]string{"/repos/project"}, opts, mock, 1, nil)[0]

	if r.Status != Skipped {
		t.Errorf("expected Skipped, got %s: %s", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "conflict") {
		t.Errorf("message should mention the conflict: %q", r.Message)
	}
	if len(mock.stashPushCalls) != 0 || len(mock.pullCalls) != 0 {
		t.Errorf("must leave the repo untouched: %d stash pushes, %d pulls", len(mock.stashPushCalls), len(mock.pullCalls))
	}
	if want := []string{"origin/main stash123"}; !slices.Equal(mock.wouldConflictArgs, want) {
		t.Errorf("WouldConflict args = %v, want %v", mock.wouldConflictArgs, want)
	}
}

func TestAll_DirtyConflictCheckFails(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.wouldConflictErr = fmt.Errorf("merge-tree unsupported")
	opts := Options{Strategy: "rebase", AutoStash: true}

	r := All([]string{"/repos/project"}, opts, mock, 1, nil)[0]

	if r.Status == Synced {
		t.Errorf("must not sync when the conflict check fails: %s", r.Message)
	}
	if len(mock.stashPushCalls) != 0 || len(mock.pullCalls) != 0 {
		t.Errorf("must leave the repo untouched: %d stash pushes, %d pulls", len(mock.stashPushCalls), len(mock.pullCalls))
	}
}

func TestAll_DirtyConflictCheckedInDryRun(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.wouldConflict = true
	opts := Options{Strategy: "rebase", AutoStash: true, DryRun: true}

	r := All([]string{"/repos/project"}, opts, mock, 1, nil)[0]

	if r.Status != Skipped || !strings.Contains(r.Message, "conflict") {
		t.Errorf("dry run should report the conflict, got %s: %s", r.Status, r.Message)
	}
}

func TestAll_DirtyNothingToStashSkipsConflictCheck(t *testing.T) {
	mock := defaultMock()
	mock.isClean = false
	mock.stashCreateOut = ""
	mock.stashPushCreated = false
	opts := Options{Strategy: "rebase", AutoStash: true}

	r := All([]string{"/repos/project"}, opts, mock, 1, nil)[0]

	if r.Status != Synced {
		t.Errorf("expected Synced, got %s: %s", r.Status, r.Message)
	}
	if len(mock.wouldConflictArgs) != 0 {
		t.Errorf("no stash commit, so no conflict check expected; got %v", mock.wouldConflictArgs)
	}
}

// defaultInWorktree returns a mock whose main checkout at /repos/project is
// on current while main is checked out in the linked worktree wt.
func defaultInWorktree(current string, wt git.Worktree) *mockGitOps {
	mock := defaultMock()
	mock.currentBranch = current
	mock.revListCount = 2
	wt.Branch = "main"
	mock.worktrees = []git.Worktree{{Path: "/repos/project", Branch: current, Main: true}, wt}
	return mock
}

func TestAll_DefaultBranchInWorktree(t *testing.T) {
	const wtPath = "/repos/project/.wt/main"
	tests := []struct {
		name       string
		current    string
		merged     bool
		wt         git.Worktree
		wtClean    bool
		dryRun     bool
		wantStatus Status
		wantPulls  []string
		wantInMsg  string
	}{
		{name: "feature branch, clean worktree", current: "feat", wt: git.Worktree{Path: wtPath}, wtClean: true,
			wantStatus: Synced, wantPulls: []string{wtPath}, wantInMsg: "2 commits in worktree .wt/main"},
		{name: "merged branch, clean worktree", current: "feat", merged: true, wt: git.Worktree{Path: wtPath}, wtClean: true,
			wantStatus: Synced, wantPulls: []string{wtPath}, wantInMsg: "in worktree .wt/main"},
		{name: "detached HEAD, clean worktree", current: "", wt: git.Worktree{Path: wtPath}, wtClean: true,
			wantStatus: Synced, wantPulls: []string{wtPath}, wantInMsg: "in worktree .wt/main"},
		{name: "locked worktree", current: "feat", wt: git.Worktree{Path: wtPath, Locked: true}, wtClean: true,
			wantStatus: Skipped, wantInMsg: "main is checked out in locked worktree .wt/main"},
		{name: "worktree with changes", current: "feat", wt: git.Worktree{Path: wtPath},
			wantStatus: Skipped, wantInMsg: "main is checked out in worktree .wt/main, which has uncommitted changes"},
		{name: "dry run", current: "feat", wt: git.Worktree{Path: wtPath}, wtClean: true, dryRun: true,
			wantStatus: Skipped, wantInMsg: "would pull, 2 commits behind, in worktree .wt/main (dry run)"},
		{name: "worktree outside the repo", current: "feat", wt: git.Worktree{Path: "/elsewhere/main"}, wtClean: true,
			wantStatus: Synced, wantPulls: []string{"/elsewhere/main"}, wantInMsg: "in worktree /elsewhere/main"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := defaultInWorktree(tt.current, tt.wt)
			mock.isMerged = tt.merged
			mock.cleanByPath = map[string]bool{tt.wt.Path: tt.wtClean}
			opts := Options{Strategy: "rebase", AutoStash: true, SwitchMergedBranch: true, DryRun: tt.dryRun}

			r := All([]string{"/repos/project"}, opts, mock, 1, nil)[0]

			if r.Status != tt.wantStatus || !strings.Contains(r.Message, tt.wantInMsg) {
				t.Errorf("got %s %q, want %s containing %q", r.Status, r.Message, tt.wantStatus, tt.wantInMsg)
			}
			if !slices.Equal(mock.pullPaths, tt.wantPulls) {
				t.Errorf("pulls in %v, want %v", mock.pullPaths, tt.wantPulls)
			}
			if len(mock.checkoutCalls) != 0 {
				t.Errorf("must not try to check out main in the main checkout: %v", mock.checkoutCalls)
			}
		})
	}
}

// A worktree whose directory is gone still claims the default branch;
// pruning it lets the usual switch go ahead.
func TestAll_DefaultBranchInMissingWorktree(t *testing.T) {
	mock := defaultInWorktree("feat", git.Worktree{Path: "/gone/main", Prunable: true})
	mock.isMerged = true
	opts := Options{Strategy: "rebase", SwitchMergedBranch: true}

	r := All([]string{"/repos/project"}, opts, mock, 1, nil)[0]

	if mock.pruneCalls != 1 {
		t.Errorf("prune calls = %d, want 1", mock.pruneCalls)
	}
	if r.Status != Switched || !slices.Equal(mock.checkoutCalls, []string{"main"}) {
		t.Errorf("got %s %q, checkouts %v; want a switch to main", r.Status, r.Message, mock.checkoutCalls)
	}
}

func TestAll_DryRunDoesNotPrune(t *testing.T) {
	mock := defaultInWorktree("feat", git.Worktree{Path: "/gone/main", Prunable: true})
	mock.isMerged = true
	All([]string{"/repos/project"}, Options{Strategy: "rebase", SwitchMergedBranch: true, DryRun: true}, mock, 1, nil)
	if mock.pruneCalls != 0 {
		t.Errorf("dry run pruned %d times", mock.pruneCalls)
	}
}
