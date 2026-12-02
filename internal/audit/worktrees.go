package audit

import (
	"log/slog"
	"path/filepath"

	"github.com/agrahamlincoln/katazuke/internal/parallel"
	"github.com/agrahamlincoln/katazuke/pkg/git"
)

// WorktreeWork is a linked worktree holding work that exists nowhere else:
// uncommitted files, or commits that no remote and no other branch has.
type WorktreeWork struct {
	Repo     string
	RepoPath string
	Path     string
	Branch   string // empty when HEAD is detached
	// Uncommitted counts changed and untracked files.
	Uncommitted int
	// Unpushed counts commits only this worktree's HEAD reaches.
	Unpushed   int
	Locked     bool
	LockReason string
}

// FindWorktreeWork lists the linked worktrees of repos that hold work
// found nowhere else, in repo order. Worktrees whose directory is gone and
// those with nothing to lose are left out.
func FindWorktreeWork(repos []string, workers int) []WorktreeWork {
	perRepo := parallel.Run(repos, workers, worktreeWorkInRepo, nil)
	var all []WorktreeWork
	for _, w := range perRepo {
		all = append(all, w...)
	}
	return all
}

func worktreeWorkInRepo(repoPath string) []WorktreeWork {
	repoName := filepath.Base(repoPath)
	worktrees, err := git.Worktrees(repoPath)
	if err != nil {
		slog.Debug("could not list worktrees", "repo", repoName, "error", err)
		return nil
	}

	var found []WorktreeWork
	for _, wt := range worktrees {
		if wt.Main || wt.Prunable {
			continue
		}
		w := WorktreeWork{Repo: repoName, RepoPath: repoPath, Path: wt.Path, Branch: wt.Branch, Locked: wt.Locked, LockReason: wt.LockReason}
		if w.Uncommitted, err = git.ChangedFiles(wt.Path); err != nil {
			slog.Debug("could not check worktree status", "worktree", wt.Path, "error", err)
		}
		if w.Unpushed, err = git.LocalOnlyCommits(wt.Path, wt.Branch); err != nil {
			slog.Debug("could not count local-only commits", "worktree", wt.Path, "error", err)
		}
		if w.Uncommitted > 0 || w.Unpushed > 0 {
			found = append(found, w)
		}
	}
	return found
}
