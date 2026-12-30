package audit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/runner"
)

// OpenWorktree checks out HEAD of repo in a worktree of its own, on no
// branch, where a run's worktrees live. closeFn removes the worktree with
// whatever the checks left in it. It may be called more than once.
func OpenWorktree(repo string, isolation config.Isolation, id string) (path string, closeFn func() error, err error) {
	if repo, err = filepath.Abs(repo); err != nil {
		return "", nil, err
	}
	path = runner.WorktreePathFor(repo, isolation, "audit-"+id)
	inside, err := runner.IsInside(path, repo)
	if err != nil {
		// On Linux a file in the way comes back as a bare "not a directory".
		return "", nil, fmt.Errorf("could not use the worktree path %s: %w", path, err)
	}
	if inside {
		return "", nil, fmt.Errorf("the worktree path %s contains the repository itself — set isolation.dir to somewhere else", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return "", nil, fmt.Errorf("could not make the worktree directory %s: %w", filepath.Dir(path), err)
	}
	existed := present(path)
	if err := git.AddWorktreeDetached(repo, path, "HEAD"); err != nil {
		err = fmt.Errorf("could not create the audit worktree at %s: %w", path, err)
		// A failing post-checkout hook fails the command and leaves the
		// worktree. What was there before is not ours to remove.
		if !existed && present(path) {
			err = errors.Join(err, removeWorktree(repo, path))
		}
		return "", nil, err
	}
	closed := false
	return path, func() error {
		if closed {
			return nil
		}
		if err := removeWorktree(repo, path); err != nil {
			return err
		}
		closed = true
		return nil
	}, nil
}

// removeWorktree removes the directory at path and git's record of it.
func removeWorktree(repo, path string) error {
	err := git.RemoveWorktreeForce(repo, path)
	if err == nil && !present(path) {
		return nil
	}
	removeErr := os.RemoveAll(path)
	if present(path) {
		return fmt.Errorf("could not remove the audit worktree at %s: %w", path, errors.Join(err, removeErr))
	}
	if err := git.PruneWorktrees(repo); err != nil {
		return fmt.Errorf("could not remove git's record of the audit worktree at %s: %w", path, err)
	}
	return nil
}

func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
