package audit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false",
	}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// repository is a git repository with one commit, in a directory of its own
// so that its worktrees are removed with it.
func repository(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(tempDir(t), "project")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "first")
	return repo
}

func worktrees(t *testing.T, repo string) []git.WorktreeEntry {
	t.Helper()
	entries, err := git.WorktreeList(repo)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestOpenWorktree(t *testing.T) {
	repo := repository(t)
	// The checkout's own changes are not part of HEAD and stay as they are.
	if err := os.WriteFile(filepath.Join(repo, "mine.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		return gitIn(t, repo, "status", "--porcelain") + gitIn(t, repo, "for-each-ref") + gitIn(t, repo, "rev-parse", "HEAD")
	}
	before := state()

	path, closeFn, err := OpenWorktree(repo, config.Isolation{}, "x1")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "path", path, filepath.Join(filepath.Dir(repo), ".kalfa-worktrees", "project", "audit-x1"))
	entries := worktrees(t, repo)
	if len(entries) != 2 || entries[1].Branch != "" || entries[1].Head != entries[0].Head {
		t.Errorf("worktrees = %+v", entries)
	}
	if !present(filepath.Join(path, "tracked.txt")) || present(filepath.Join(path, "mine.txt")) {
		t.Error("the worktree is not a checkout of HEAD")
	}

	for _, name := range []string{"tracked.txt", "left-behind.txt"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	equal(t, "repository while open", state(), before)
	if err := closeFn(); err != nil {
		t.Fatal(err)
	}
	if present(path) || len(worktrees(t, repo)) != 1 {
		t.Error("the worktree is still there")
	}
	equal(t, "repository", state(), before)

	// A second close leaves alone what has taken the path since.
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := closeFn(); err != nil || !present(path) {
		t.Errorf("second close: %v", err)
	}
}

func TestOpenWorktreeCloseWithoutGitsHelp(t *testing.T) {
	repo := repository(t)
	path, closeFn, err := OpenWorktree(repo, config.Isolation{}, "x1")
	if err != nil {
		t.Fatal(err)
	}
	// git refuses to remove a worktree without its .git file.
	if err := os.Remove(filepath.Join(path, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := closeFn(); err != nil {
		t.Fatal(err)
	}
	if present(path) || len(worktrees(t, repo)) != 1 {
		t.Error("the worktree is still there")
	}
}

func TestOpenWorktreeRefuses(t *testing.T) {
	// A repository inside the directory its worktree would take.
	outer := tempDir(t)
	repo := filepath.Join(outer, "audit-x1", "project")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err := OpenWorktree(repo, config.Isolation{Dir: &outer}, "x1")
	if err == nil || !strings.Contains(err.Error(), "contains the repository") {
		t.Errorf("error = %v", err)
	}
	if !present(repo) {
		t.Error("the repository is gone")
	}
}

func TestOpenWorktreeCleansUpAfterAFailedHook(t *testing.T) {
	repo := repository(t)
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "config", "core.hooksPath", filepath.Dir(hook))
	if _, _, err := OpenWorktree(repo, config.Isolation{}, "x1"); err == nil {
		t.Fatal("no error")
	}
	if len(worktrees(t, repo)) != 1 {
		t.Error("the worktree is still registered")
	}
}
