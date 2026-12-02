package branches_test

import (
	"strings"
	"testing"

	"github.com/agrahamlincoln/katazuke/internal/branches"
	"github.com/agrahamlincoln/katazuke/internal/github"
	"github.com/agrahamlincoln/katazuke/internal/merge"
	"github.com/agrahamlincoln/katazuke/pkg/git"
	"github.com/agrahamlincoln/katazuke/test/helpers"
)

// fakePRs answers BranchPRInfo from a fixed map of branch to PR.
type fakePRs map[string]*github.PRInfo

func (f fakePRs) BranchPRInfo(_, _, branch string) (*github.PRInfo, error) {
	if info, ok := f[branch]; ok {
		return info, nil
	}
	return &github.PRInfo{State: github.PRStateNone}, nil
}

func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	sha, err := git.RevParse(dir, ref)
	if err != nil {
		t.Fatalf("rev-parse %s: %v", ref, err)
	}
	return sha
}

// commitOn creates a commit touching name on the current branch.
func commitOn(repo *helpers.TestRepo, name string) {
	repo.WriteFile(name, name)
	repo.AddFile(name)
	repo.Commit("add " + name)
}

// TestFindMerged_GitHubMergeRequiresLocalCommitsInPR covers squash-merged
// branches, which git does not see as merged. A merged PR with the same
// branch name only counts when the PR head contains every local commit;
// otherwise force-deleting the branch would lose work.
func TestFindMerged_GitHubMergeRequiresLocalCommitsInPR(t *testing.T) {
	repo := helpers.NewTestRepo(t, "squash")
	repo.AddRemote("origin", "git@github.com:owner/squash.git")

	// same: local tip is the PR head.
	repo.CreateBranch("same")
	commitOn(repo, "same.txt")
	sameHead := revParse(t, repo.Path, "HEAD")
	repo.Checkout("main")

	// behind: PR head has a commit the local branch lacks (pushed from
	// elsewhere). Every local commit is in the PR.
	repo.CreateBranch("behind")
	commitOn(repo, "behind-1.txt")
	commitOn(repo, "behind-2.txt")
	behindHead := revParse(t, repo.Path, "HEAD")
	gitRun(t, repo.Path, "reset", "--hard", "HEAD~1")
	repo.Checkout("main")

	// ahead: a commit made locally after the PR merged.
	repo.CreateBranch("ahead")
	commitOn(repo, "ahead-1.txt")
	aheadPRHead := revParse(t, repo.Path, "HEAD")
	commitOn(repo, "ahead-2.txt")
	repo.Checkout("main")

	// reused: branch name reused for new work after an old PR merged.
	repo.CreateBranch("reused")
	commitOn(repo, "reused.txt")
	repo.Checkout("main")

	// unknown: PR head commit is not present locally.
	repo.CreateBranch("unknown")
	commitOn(repo, "unknown.txt")
	repo.Checkout("main")

	merged := func(head string) *github.PRInfo {
		return &github.PRInfo{Number: 1, State: github.PRStateMerged, HeadSHA: head}
	}
	prs := fakePRs{
		"same":    merged(sameHead),
		"behind":  merged(behindHead),
		"ahead":   merged(aheadPRHead),
		"reused":  merged(sameHead),
		"unknown": merged(strings.Repeat("ab", 20)),
	}
	detector := merge.NewDetector(merge.RealGitChecker{}, prs)

	results, err := branches.FindMerged([]string{repo.Path}, detector, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range results {
		got[r.Branch] = r.ForceDelete
	}
	for _, b := range []string{"same", "behind"} {
		if force, ok := got[b]; !ok || !force {
			t.Errorf("%s: want detected as GitHub-merged (force delete), got present=%v force=%v", b, ok, force)
		}
	}
	for _, b := range []string{"ahead", "reused", "unknown"} {
		if _, ok := got[b]; ok {
			t.Errorf("%s: has local commits outside the PR head, must not be reported as merged", b)
		}
	}
}
