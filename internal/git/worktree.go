package git

import (
	"strings"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// AddWorktree creates a worktree at path on a NEW branch, starting at
// startPoint.
func AddWorktree(cwd, path, branch, startPoint string) error {
	_, err := run(concat(longPaths, []string{"worktree", "add", "-b", branch, path, startPoint}), cwd)
	return err
}

// AddWorktreeDetached creates a worktree at path with a detached HEAD at
// startPoint.
func AddWorktreeDetached(cwd, path, startPoint string) error {
	_, err := run(concat(longPaths, []string{"worktree", "add", "--detach", path, startPoint}), cwd)
	return err
}

// AbsoluteGitDir is the absolute path of the git directory of the checkout
// at cwd.
func AbsoluteGitDir(cwd string) (string, error) {
	return run([]string{"rev-parse", "--absolute-git-dir"}, cwd)
}

// AddWorktreeForBranch creates a worktree at path checking out an EXISTING
// branch.
func AddWorktreeForBranch(cwd, path, branch string) error {
	_, err := run(concat(longPaths, []string{"worktree", "add", path, branch}), cwd)
	return err
}

// RemoveWorktree removes a worktree; git refuses one with uncommitted
// changes.
func RemoveWorktree(cwd, path string) error {
	_, err := run([]string{"worktree", "remove", path}, cwd)
	return err
}

// PruneWorktrees forgets worktrees whose directories were deleted by hand.
func PruneWorktrees(cwd string) error {
	if fastPruneWorktreesIsNoop(cwd) {
		return nil
	}
	_, err := run([]string{"worktree", "prune"}, cwd)
	return err
}

// WorktreeEntry is one entry of `git worktree list --porcelain`. An empty
// Head or Branch means absent; Branch is the short name.
type WorktreeEntry struct {
	Path   string
	Head   string
	Branch string
}

// WorktreeList is `git worktree list --porcelain`, parsed. The first entry
// is the main checkout.
func WorktreeList(cwd string) ([]WorktreeEntry, error) {
	out, err := run([]string{"worktree", "list", "--porcelain"}, cwd)
	if err != nil {
		return nil, err
	}
	entries := []WorktreeEntry{}
	current := -1
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			entries = append(entries, WorktreeEntry{Path: jsstr.Trim(line[len("worktree "):])})
			current = len(entries) - 1
		case current >= 0 && strings.HasPrefix(line, "HEAD "):
			entries[current].Head = jsstr.Trim(line[len("HEAD "):])
		case current >= 0 && strings.HasPrefix(line, "branch "):
			entries[current].Branch = strings.TrimPrefix(jsstr.Trim(line[len("branch "):]), "refs/heads/")
		}
	}
	return entries, nil
}

// AddWorktreeReset creates a worktree at path on branch, (re)set to
// startPoint (`worktree add -B`).
func AddWorktreeReset(cwd, path, branch, startPoint string) error {
	_, err := run(concat(longPaths, []string{"worktree", "add", "-B", branch, path, startPoint}), cwd)
	return err
}

// RemoveWorktreeForce removes a lane's worktree even when it is dirty.
func RemoveWorktreeForce(cwd, path string) error {
	_, err := run([]string{"worktree", "remove", "--force", "--force", path}, cwd)
	return err
}
