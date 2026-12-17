package merge

import "github.com/agrahamlincoln/katazuke/pkg/git"

// RealGitChecker implements GitChecker using the pkg/git package.
type RealGitChecker struct{}

// IsMerged returns true if branch has been merged into base.
func (RealGitChecker) IsMerged(repoPath, branch, base string) (bool, error) {
	return git.IsMerged(repoPath, branch, base)
}

// MergedBranches returns local branches merged into the given base branch.
func (RealGitChecker) MergedBranches(repoPath, base string) ([]string, error) {
	return git.MergedBranches(repoPath, base)
}

// IsAncestor reports whether ancestor is reachable from descendant.
func (RealGitChecker) IsAncestor(repoPath, ancestor, descendant string) (bool, error) {
	return git.IsAncestor(repoPath, ancestor, descendant)
}

// RemoteURL returns the fetch URL of the given remote.
func (RealGitChecker) RemoteURL(repoPath, remote string) (string, error) {
	return git.RemoteURL(repoPath, remote)
}

// HasCommit reports whether the commit exists in the local repository.
func (RealGitChecker) HasCommit(repoPath, sha string) bool {
	return git.HasCommit(repoPath, sha)
}

// FetchPullHead downloads a pull request's head commit from the remote.
func (RealGitChecker) FetchPullHead(repoPath, remote string, number int) error {
	return git.FetchPullHead(repoPath, remote, number)
}
