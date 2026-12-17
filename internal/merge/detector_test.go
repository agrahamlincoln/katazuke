package merge_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/agrahamlincoln/katazuke/internal/github"
	"github.com/agrahamlincoln/katazuke/internal/merge"
)

type mockGitChecker struct {
	isMerged       bool
	isMergedErr    error
	mergedBranches []string
	mergedErr      error
	remoteURL      string
	remoteURLErr   error
	// notInPRHead lists branches whose tip the PR head does not contain;
	// every other branch is contained, as when the tip equals the PR head.
	notInPRHead map[string]bool
	ancestorErr error
	// headMissing makes HasCommit report false until FetchPullHead succeeds.
	headMissing bool
	fetchErr    error
	fetchCalls  int

	isMergedCalls  int
	mergedBrCalls  int
	remoteURLCalls int
}

func (m *mockGitChecker) IsMerged(_, _, _ string) (bool, error) {
	m.isMergedCalls++
	return m.isMerged, m.isMergedErr
}

func (m *mockGitChecker) MergedBranches(_, _ string) ([]string, error) {
	m.mergedBrCalls++
	return m.mergedBranches, m.mergedErr
}

func (m *mockGitChecker) RemoteURL(_, _ string) (string, error) {
	m.remoteURLCalls++
	return m.remoteURL, m.remoteURLErr
}

func (m *mockGitChecker) IsAncestor(_, branch, _ string) (bool, error) {
	if m.ancestorErr != nil {
		return false, m.ancestorErr
	}
	return !m.notInPRHead[branch], nil
}

func (m *mockGitChecker) HasCommit(_, _ string) bool {
	return !m.headMissing
}

func (m *mockGitChecker) FetchPullHead(_, _ string, _ int) error {
	m.fetchCalls++
	if m.fetchErr != nil {
		return m.fetchErr
	}
	m.headMissing = false
	return nil
}

type mockPRChecker struct {
	info  *github.PRInfo
	err   error
	calls int
}

func (m *mockPRChecker) BranchPRInfo(_, _, _ string) (*github.PRInfo, error) {
	m.calls++
	return m.info, m.err
}

// branchAwarePRMock returns different PR info per branch name, tracking
// which branches were queried.
type branchAwarePRMock struct {
	states map[string]github.PRInfo
	calls  []string
}

func (m *branchAwarePRMock) BranchPRInfo(_, _, branch string) (*github.PRInfo, error) {
	m.calls = append(m.calls, branch)
	if info, ok := m.states[branch]; ok {
		return &info, nil
	}
	return &github.PRInfo{State: github.PRStateNone}, nil
}

func TestIsMerged_GitSaysMerged(t *testing.T) {
	gitMock := &mockGitChecker{isMerged: true}
	prMock := &mockPRChecker{}
	d := merge.NewDetector(gitMock, prMock)

	merged, err := d.IsMerged("/repo", "feature", "main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !merged {
		t.Error("expected merged=true when git says merged")
	}
	if prMock.calls != 0 {
		t.Error("should not call PR API when git says merged")
	}
}

func TestIsMerged_GitNotMerged_APIMerged(t *testing.T) {
	gitMock := &mockGitChecker{
		isMerged:  false,
		remoteURL: "git@github.com:owner/repo.git",
	}
	prMock := &mockPRChecker{info: &github.PRInfo{State: github.PRStateMerged, HeadSHA: "head"}}
	d := merge.NewDetector(gitMock, prMock)

	merged, err := d.IsMerged("/repo", "feature", "main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !merged {
		t.Error("expected merged=true when API says merged")
	}
	if prMock.calls != 1 {
		t.Errorf("expected 1 PR API call, got %d", prMock.calls)
	}
}

func TestIsMerged_GitNotMerged_APINotMerged(t *testing.T) {
	gitMock := &mockGitChecker{
		isMerged:  false,
		remoteURL: "git@github.com:owner/repo.git",
	}
	prMock := &mockPRChecker{info: &github.PRInfo{State: github.PRStateNone}}
	d := merge.NewDetector(gitMock, prMock)

	merged, err := d.IsMerged("/repo", "feature", "main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged {
		t.Error("expected merged=false when neither git nor API says merged")
	}
}

func TestIsMerged_NilPRChecker(t *testing.T) {
	gitMock := &mockGitChecker{isMerged: false}
	d := merge.NewDetector(gitMock, nil)

	merged, err := d.IsMerged("/repo", "feature", "main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged {
		t.Error("expected merged=false in git-only mode")
	}
}

func TestIsMerged_APIError_GracefulFallback(t *testing.T) {
	gitMock := &mockGitChecker{
		isMerged:  false,
		remoteURL: "git@github.com:owner/repo.git",
	}
	prMock := &mockPRChecker{err: fmt.Errorf("API rate limit")}
	d := merge.NewDetector(gitMock, prMock)

	merged, err := d.IsMerged("/repo", "feature", "main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged {
		t.Error("expected merged=false on API error")
	}
}

func TestIsMerged_NonGitHubRemote(t *testing.T) {
	gitMock := &mockGitChecker{
		isMerged:  false,
		remoteURL: "git@gitlab.com:owner/repo.git",
	}
	prMock := &mockPRChecker{}
	d := merge.NewDetector(gitMock, prMock)

	merged, err := d.IsMerged("/repo", "feature", "main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged {
		t.Error("expected merged=false for non-GitHub remote")
	}
	if prMock.calls != 0 {
		t.Error("should not call PR API for non-GitHub remote")
	}
}

func TestMergedBranches_UnionOfGitAndAPI(t *testing.T) {
	gitMock := &mockGitChecker{
		mergedBranches: []string{"branch-a"},
		remoteURL:      "https://github.com/owner/repo.git",
	}
	prMock := &mockPRChecker{info: &github.PRInfo{State: github.PRStateMerged, HeadSHA: "head"}}
	d := merge.NewDetector(gitMock, prMock)

	all := []string{"branch-a", "branch-b", "branch-c"}
	result, err := d.MergedBranches("/repo", "main", all)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// branch-a is git-merged; branch-b and branch-c should be API-checked.
	// Since prMock always returns PRStateMerged, all three should be in result.
	if len(result) != 3 {
		t.Fatalf("expected 3 merged branches, got %d: %v", len(result), result)
	}

	resultMap := make(map[string]merge.DetectedBranch, len(result))
	for _, b := range result {
		resultMap[b.Name] = b
	}
	for _, want := range []string{"branch-a", "branch-b", "branch-c"} {
		if _, ok := resultMap[want]; !ok {
			t.Errorf("expected %q in result", want)
		}
	}

	// Verify detection methods.
	if resultMap["branch-a"].Method != merge.DetectedByGit {
		t.Error("expected branch-a to be DetectedByGit")
	}
	if resultMap["branch-b"].Method != merge.DetectedByGitHub {
		t.Error("expected branch-b to be DetectedByGitHub")
	}
	if resultMap["branch-c"].Method != merge.DetectedByGitHub {
		t.Error("expected branch-c to be DetectedByGitHub")
	}

	// branch-a is already git-merged, so only branch-b and branch-c should
	// be checked via API.
	if prMock.calls != 2 {
		t.Errorf("expected 2 PR API calls, got %d", prMock.calls)
	}
}

func TestMergedBranches_PassesCorrectBranchNames(t *testing.T) {
	gitMock := &mockGitChecker{
		mergedBranches: []string{"already-merged"},
		remoteURL:      "https://github.com/owner/repo.git",
	}
	prMock := &branchAwarePRMock{
		states: map[string]github.PRInfo{
			"squash-merged": {State: github.PRStateMerged, HeadSHA: "head"},
			"still-open":    {State: github.PRStateOpen},
		},
	}
	d := merge.NewDetector(gitMock, prMock)

	all := []string{"already-merged", "squash-merged", "still-open"}
	result, err := d.MergedBranches("/repo", "main", all)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Only squash-merged and already-merged should be in the result.
	if len(result) != 2 {
		t.Fatalf("expected 2 merged branches, got %d: %v", len(result), result)
	}

	resultMap := make(map[string]merge.DetectedBranch, len(result))
	for _, b := range result {
		resultMap[b.Name] = b
	}
	if _, ok := resultMap["already-merged"]; !ok {
		t.Error("expected already-merged in result")
	}
	if _, ok := resultMap["squash-merged"]; !ok {
		t.Error("expected squash-merged in result")
	}
	if resultMap["already-merged"].Method != merge.DetectedByGit {
		t.Error("expected already-merged to be DetectedByGit")
	}
	if resultMap["squash-merged"].Method != merge.DetectedByGitHub {
		t.Error("expected squash-merged to be DetectedByGitHub")
	}

	// already-merged is git-merged, so only the other two should hit the API.
	if len(prMock.calls) != 2 {
		t.Fatalf("expected 2 API calls, got %d: %v", len(prMock.calls), prMock.calls)
	}
	for _, name := range prMock.calls {
		if name == "already-merged" {
			t.Error("should not call API for git-merged branch")
		}
	}

	// Remote URL should be resolved exactly once (hoisted out of loop).
	if gitMock.remoteURLCalls != 1 {
		t.Errorf("expected 1 RemoteURL call, got %d", gitMock.remoteURLCalls)
	}
}

func TestMergedBranches_ThreadsPRInfo(t *testing.T) {
	gitMock := &mockGitChecker{
		mergedBranches: []string{},
		remoteURL:      "https://github.com/owner/repo.git",
	}
	prMock := &branchAwarePRMock{
		states: map[string]github.PRInfo{
			"squash-merged": {
				State:          github.PRStateMerged,
				HeadSHA:        "head",
				Number:         42,
				MergedAt:       time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC),
				MergeCommitSHA: "abc123deadbeef",
			},
		},
	}
	d := merge.NewDetector(gitMock, prMock)

	all := []string{"squash-merged"}
	result, err := d.MergedBranches("/repo", "main", all)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result) != 1 {
		t.Fatalf("expected 1 result, got %d", len(result))
	}
	if result[0].PRNumber != 42 {
		t.Errorf("expected PRNumber 42, got %d", result[0].PRNumber)
	}
	if result[0].PRMergedAt.IsZero() {
		t.Error("expected PRMergedAt to be set")
	}
	if result[0].Method != merge.DetectedByGitHub {
		t.Error("expected DetectedByGitHub")
	}
	if result[0].MergeCommitSHA != "abc123deadbeef" {
		t.Errorf("expected MergeCommitSHA abc123deadbeef, got %q", result[0].MergeCommitSHA)
	}
}

func TestMergedBranches_NilPRChecker(t *testing.T) {
	gitMock := &mockGitChecker{
		mergedBranches: []string{"branch-a"},
	}
	d := merge.NewDetector(gitMock, nil)

	all := []string{"branch-a", "branch-b"}
	result, err := d.MergedBranches("/repo", "main", all)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result) != 1 {
		t.Fatalf("expected 1 merged branch in git-only mode, got %d: %v", len(result), result)
	}
	if result[0].Name != "branch-a" {
		t.Errorf("expected branch-a, got %q", result[0].Name)
	}
	if result[0].Method != merge.DetectedByGit {
		t.Error("expected DetectedByGit in git-only mode")
	}
}

func TestGitHubMergeRequiresPRHeadToContainBranch(t *testing.T) {
	tests := []struct {
		name    string
		headSHA string
		git     mockGitChecker
	}{
		{name: "local commits outside PR head", headSHA: "head", git: mockGitChecker{notInPRHead: map[string]bool{"feature": true}}},
		{name: "comparison fails", headSHA: "head", git: mockGitChecker{ancestorErr: fmt.Errorf("bad object")}},
		{name: "PR has no head SHA", headSHA: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gitMock := tt.git
			gitMock.remoteURL = "git@github.com:owner/repo.git"
			prMock := &mockPRChecker{info: &github.PRInfo{State: github.PRStateMerged, HeadSHA: tt.headSHA, Number: 7}}
			d := merge.NewDetector(&gitMock, prMock)

			merged, err := d.IsMerged("/repo", "feature", "main")
			if err != nil {
				t.Fatalf("IsMerged: unexpected error: %v", err)
			}
			if merged {
				t.Error("IsMerged = true, want false")
			}

			result, err := d.MergedBranches("/repo", "main", []string{"feature"})
			if err != nil {
				t.Fatalf("MergedBranches: unexpected error: %v", err)
			}
			if len(result) != 0 {
				t.Errorf("MergedBranches = %v, want none", result)
			}
		})
	}
}

func TestGitHubMergeFetchesMissingPRHead(t *testing.T) {
	tests := []struct {
		name       string
		git        mockGitChecker
		wantMerged bool
	}{
		{name: "fetched head contains branch", git: mockGitChecker{headMissing: true}, wantMerged: true},
		{name: "fetched head lacks local commits", git: mockGitChecker{headMissing: true, notInPRHead: map[string]bool{"feature": true}}},
		{name: "fetch fails", git: mockGitChecker{headMissing: true, fetchErr: fmt.Errorf("no such ref")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gitMock := tt.git
			gitMock.remoteURL = "git@github.com:owner/repo.git"
			prMock := &mockPRChecker{info: &github.PRInfo{State: github.PRStateMerged, HeadSHA: "head", Number: 7}}
			d := merge.NewDetector(&gitMock, prMock)

			merged, err := d.IsMerged("/repo", "feature", "main")
			if err != nil {
				t.Fatalf("IsMerged: unexpected error: %v", err)
			}
			if merged != tt.wantMerged {
				t.Errorf("IsMerged = %v, want %v", merged, tt.wantMerged)
			}
			if gitMock.fetchCalls != 1 {
				t.Errorf("FetchPullHead calls = %d, want 1", gitMock.fetchCalls)
			}
		})
	}
}

func TestGitHubMergeSkipsFetchWhenPRHeadIsLocal(t *testing.T) {
	gitMock := &mockGitChecker{remoteURL: "git@github.com:owner/repo.git"}
	prMock := &mockPRChecker{info: &github.PRInfo{State: github.PRStateMerged, HeadSHA: "head", Number: 7}}
	d := merge.NewDetector(gitMock, prMock)

	merged, err := d.IsMerged("/repo", "feature", "main")
	if err != nil {
		t.Fatalf("IsMerged: unexpected error: %v", err)
	}
	if !merged {
		t.Error("IsMerged = false, want true")
	}
	if gitMock.fetchCalls != 0 {
		t.Errorf("FetchPullHead calls = %d, want 0", gitMock.fetchCalls)
	}
}
