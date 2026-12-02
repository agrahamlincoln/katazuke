package branches

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/agrahamlincoln/katazuke/internal/merge"
	"github.com/agrahamlincoln/katazuke/internal/parallel"
	"github.com/agrahamlincoln/katazuke/pkg/git"
)

// StaleBranch represents a branch that has not been committed to within
// the configured staleness threshold and has not been merged.
type StaleBranch struct {
	RepoPath          string
	RepoName          string
	Branch            string
	LastCommit        time.Time
	LastCommitMessage string
	CommitsAhead      int
	CommitsBehind     int
	HasRemote         bool
	// IsLocalOnly is true when the branch has no remote tracking branch.
	// These are candidates for cleanup but require extra caution since
	// commits may not exist anywhere else.
	IsLocalOnly bool
	// IsAutomation is true for branches matching known automation patterns
	// (e.g. dependabot/*, renovate/*, release-please--*).
	IsAutomation bool
	// IsOwnBranch is true when the user is the sole author of all commits
	// on this branch since it diverged from the default branch.
	IsOwnBranch bool
	// PRNumber is the GitHub PR number if the branch has a merged PR.
	PRNumber int
	// PRMergedAt is the timestamp when the PR was merged.
	PRMergedAt time.Time
	// PRUnchecked is true when the branch has a GitHub remote but its PR
	// state could not be fetched, so it may still have an open PR.
	PRUnchecked bool
}

// Label returns a display string for the stale branch in the form "repo: branch".
func (s StaleBranch) Label() string {
	return fmt.Sprintf("%s: %s", s.RepoName, s.Branch)
}

// automationPrefixes lists branch name prefixes created by automation tools.
// These branches should be cleaned up locally when safe, but never deleted
// from remotes since the automation tool manages them.
var automationPrefixes = []string{
	"dependabot/",
	"renovate/",
	"release-please--",
}

// IsAutomationBranch returns true if the branch name matches a known
// automation pattern.
func IsAutomationBranch(branch string) bool {
	for _, prefix := range automationPrefixes {
		if strings.HasPrefix(branch, prefix) {
			return true
		}
	}
	return false
}

// FindStale scans the given repositories and returns branches whose last commit
// is older than the given threshold. Merged branches, the default branch, and
// the currently checked out branch are excluded. Work is parallelized across
// the given number of workers. The detector combines local git checks with
// GitHub API lookups to determine which branches are merged.
func FindStale(repos []string, threshold time.Duration, detector *merge.Detector, workers int, onProgress func(completed, total int)) ([]StaleBranch, error) {
	cutoff := time.Now().Add(-threshold)

	var resultCb func(int, int, []StaleBranch)
	if onProgress != nil {
		resultCb = func(completed, total int, _ []StaleBranch) {
			onProgress(completed, total)
		}
	}

	repoResults := parallel.Run(repos, workers, func(repoPath string) []StaleBranch {
		return findStaleInRepo(repoPath, cutoff, detector)
	}, resultCb)

	results := make([]StaleBranch, 0, len(repoResults))
	for _, rr := range repoResults {
		results = append(results, rr...)
	}
	return results, nil
}

func findStaleInRepo(repoPath string, cutoff time.Time, detector *merge.Detector) []StaleBranch {
	scan, ok := scanRepoBranches(repoPath, detector)
	if !ok {
		return nil
	}
	mergedSet := make(map[string]bool, len(scan.merged))
	for _, d := range scan.merged {
		mergedSet[d.Name] = true
	}

	// Get the user's identity for authorship checking.
	userEmail, _ := git.ConfigValue(repoPath, "user.email")

	var results []StaleBranch
	for _, branch := range scan.candidates {
		if mergedSet[branch] {
			continue
		}
		// A worktree that still has the branch checked out is in use.
		if _, inWorktree := scan.worktrees[branch]; inWorktree {
			continue
		}
		if sb, ok := staleBranchFor(repoPath, scan, branch, userEmail, cutoff); ok {
			results = append(results, sb)
		}
	}

	return results
}

// staleBranchFor gathers a branch's details and reports whether its last
// commit is older than cutoff.
func staleBranchFor(repoPath string, scan repoBranchScan, branch, userEmail string, cutoff time.Time) (StaleBranch, bool) {
	commitDate, err := git.CommitDate(repoPath, branch)
	if err != nil {
		slog.Warn("could not get commit date, skipping branch",
			"repo", scan.name, "branch", branch, "error", err)
		return StaleBranch{}, false
	}

	if commitDate.After(cutoff) {
		return StaleBranch{}, false
	}

	ahead, behind, err := git.CommitsAheadBehind(repoPath, branch, scan.defaultBranch)
	if err != nil {
		slog.Warn("could not get ahead/behind counts",
			"repo", scan.name, "branch", branch, "error", err)
	}

	hasRemote := false
	if git.HasRemote(repoPath, "origin") {
		hasRemote, err = git.HasRemoteBranch(repoPath, "origin", branch)
		if err != nil {
			slog.Debug("could not check remote branch",
				"repo", scan.name, "branch", branch, "error", err)
		}
	}

	subject, err := git.CommitSubject(repoPath, branch)
	if err != nil {
		slog.Warn("could not get commit subject",
			"repo", scan.name, "branch", branch, "error", err)
	}

	return StaleBranch{
		RepoPath:          repoPath,
		RepoName:          scan.name,
		Branch:            branch,
		LastCommit:        commitDate,
		LastCommitMessage: subject,
		CommitsAhead:      ahead,
		CommitsBehind:     behind,
		HasRemote:         hasRemote,
		IsLocalOnly:       !hasRemote && !git.HasUpstream(repoPath, branch),
		IsAutomation:      IsAutomationBranch(branch),
		IsOwnBranch:       checkAuthorship(repoPath, scan.defaultBranch, userEmail, scan.name, authorshipRefs(branch, hasRemote)...),
	}, true
}

// authorshipRefs lists the refs whose commits a delete would drop: the
// local branch and, when it exists, its remote-tracking branch, which may
// hold commits pushed by others.
func authorshipRefs(branch string, hasRemote bool) []string {
	if hasRemote {
		return []string{branch, "refs/remotes/origin/" + branch}
	}
	return []string{branch}
}

// checkAuthorship reports whether userEmail authored every commit on the
// given refs since they diverged from base. Callers use the answer to
// delete the branch's remote, so it is false whenever authorship cannot be
// confirmed: unknown identity or a failed log. A branch with no commits
// of its own is the user's, since deleting it loses nothing.
func checkAuthorship(repoPath, base, userEmail, repoName string, refs ...string) bool {
	if userEmail == "" {
		slog.Debug("user.email not set, cannot confirm authorship", "repo", repoName)
		return false
	}
	authors, err := git.CommitAuthors(repoPath, base, refs...)
	if err != nil {
		slog.Debug("could not check commit authors",
			"repo", repoName, "refs", refs, "error", err)
		return false
	}
	for _, a := range authors {
		if !strings.EqualFold(a, userEmail) {
			return false
		}
	}
	return true
}
