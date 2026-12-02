// Package github provides a client for querying the GitHub API,
// primarily to check repository metadata such as archive status.
package github

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// Client wraps GitHub API access.
type Client struct {
	rest *api.RESTClient
}

// errNoClient is returned by API methods when NewClient could not build
// any REST client.
var errNoClient = errors.New("no GitHub API client available")

// NewClient creates a GitHub client. It uses the gh CLI's authentication,
// falling back to the provided token. With neither, the client is not
// Authenticated and every API call returns an error.
func NewClient(token string) *Client {
	c := &Client{}

	// Try default gh CLI authentication first.
	rest, err := api.DefaultRESTClient()
	if err == nil {
		slog.Debug("using gh CLI authentication")
		c.rest = rest
		return c
	}
	slog.Debug("gh CLI auth not available", "error", err)

	// Fall back to explicit token.
	if token != "" {
		rest, err = api.NewRESTClient(api.ClientOptions{
			AuthToken: token,
		})
		if err == nil {
			slog.Debug("using explicit token authentication")
			c.rest = rest
			return c
		}
		slog.Debug("token auth failed", "error", err)
	}

	// go-gh refuses to build a client without a token, so there is no
	// unauthenticated fallback. API methods return errNoClient.
	slog.Debug("no GitHub credentials, API checks disabled")
	return c
}

// Authenticated reports whether the client can call the GitHub API.
func (c *Client) Authenticated() bool {
	return c.rest != nil
}

// repoResponse holds the fields we care about from GET /repos/{owner}/{repo}.
type repoResponse struct {
	Archived bool `json:"archived"`
}

// IsArchived checks if a repository is archived on GitHub.
func (c *Client) IsArchived(owner, repo string) (bool, error) {
	if c.rest == nil {
		return false, errNoClient
	}

	var resp repoResponse
	err := c.rest.Get(fmt.Sprintf("repos/%s/%s", owner, repo), &resp)
	if err != nil {
		return false, fmt.Errorf("querying %s/%s: %w", owner, repo, err)
	}
	return resp.Archived, nil
}

// PRState represents the state of a GitHub pull request for a branch.
type PRState string

const (
	// PRStateNone means no PR was found for the branch.
	PRStateNone PRState = "none"
	// PRStateOpen means a PR is currently open.
	PRStateOpen PRState = "open"
	// PRStateMerged means the PR was merged.
	PRStateMerged PRState = "merged"
	// PRStateClosed means the PR was closed without merging.
	PRStateClosed PRState = "closed"
)

// prSearchResponse holds the response from the GitHub pulls API.
type prSearchResponse struct {
	Number         int    `json:"number"`
	State          string `json:"state"`
	MergedAt       string `json:"merged_at"`
	MergeCommitSHA string `json:"merge_commit_sha"`
	Head           struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// PRInfo contains detailed information about a pull request for a branch.
type PRInfo struct {
	Number         int
	State          PRState
	MergedAt       time.Time
	HeadSHA        string
	MergeCommitSHA string
}

// BranchPRInfo returns detailed PR information for a branch. When no PR exists,
// the returned PRInfo has State set to PRStateNone.
func (c *Client) BranchPRInfo(owner, repo, branch string) (*PRInfo, error) {
	if c.rest == nil {
		return nil, errNoClient
	}

	var prs []prSearchResponse
	err := c.rest.Get(
		// Branch names may contain query metacharacters such as '#' or '+'.
		fmt.Sprintf("repos/%s/%s/pulls?head=%s&state=all&per_page=1&sort=updated&direction=desc",
			owner, repo, url.QueryEscape(owner+":"+branch)),
		&prs,
	)
	if err != nil {
		return nil, fmt.Errorf("querying PRs for %s/%s branch %s: %w", owner, repo, branch, err)
	}

	if len(prs) == 0 {
		return &PRInfo{State: PRStateNone}, nil
	}

	pr := prs[0]
	info := &PRInfo{
		Number:         pr.Number,
		HeadSHA:        pr.Head.SHA,
		MergeCommitSHA: pr.MergeCommitSHA,
	}

	switch {
	case pr.State == "open":
		info.State = PRStateOpen
	case pr.MergedAt != "":
		info.State = PRStateMerged
		if t, err := time.Parse(time.RFC3339, pr.MergedAt); err == nil {
			info.MergedAt = t
		}
	default:
		info.State = PRStateClosed
	}

	return info, nil
}

// commitResponse holds the fields needed to determine merge method.
type commitResponse struct {
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
}

// PRMergeMethod determines how a PR was merged by inspecting the merge commit.
// Returns "merge" for merge commits (2+ parents). Returns "squash" for
// single-parent commits, which includes both squash-merges and rebase-merges
// (indistinguishable without additional heuristics).
func (c *Client) PRMergeMethod(owner, repo, mergeCommitSHA string) (string, error) {
	if c.rest == nil {
		return "", errNoClient
	}
	if mergeCommitSHA == "" {
		return "", nil
	}

	var resp commitResponse
	err := c.rest.Get(fmt.Sprintf("repos/%s/%s/commits/%s", owner, repo, mergeCommitSHA), &resp)
	if err != nil {
		return "", fmt.Errorf("querying commit %s for %s/%s: %w", mergeCommitSHA, owner, repo, err)
	}

	if len(resp.Parents) >= 2 {
		return "merge", nil
	}
	return "squash", nil
}

// sshRemoteRe matches SSH-style GitHub remote URLs:
//
//	git@github.com:owner/repo.git
var sshRemoteRe = regexp.MustCompile(`^git@github\.com:([^/]+)/([^/]+?)(?:\.git)?$`)

// ParseGitHubRemote extracts owner and repo from a GitHub remote URL.
// Supports both SSH (git@github.com:owner/repo.git) and HTTPS
// (https://github.com/owner/repo.git) formats.
func ParseGitHubRemote(remote string) (owner, repo string, ok bool) {
	// Try SSH format first.
	if m := sshRemoteRe.FindStringSubmatch(remote); m != nil {
		return m[1], m[2], true
	}

	// Try HTTPS format.
	remote = strings.TrimSuffix(remote, ".git")
	for _, prefix := range []string{"https://github.com/", "http://github.com/"} {
		if rest, found := strings.CutPrefix(remote, prefix); found {
			parts := strings.SplitN(rest, "/", 3)
			if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
				return parts[0], parts[1], true
			}
		}
	}

	return "", "", false
}
