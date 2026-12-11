package git

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// samePath compares two paths after resolving links, case-insensitively on
// Windows.
func samePath(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ra, rb)
	}
	return ra == rb
}

func TestWorktrees(t *testing.T) {
	t.Parallel()
	t.Run("add, list and remove", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		head := commitFile(t, dir, "a.txt", "a\n", "first")
		wt := filepath.Join(t.TempDir(), "lane")
		if err := AddWorktree(dir, wt, "lane", "HEAD"); err != nil {
			t.Fatal(err)
		}
		list := must(WorktreeList(dir))
		if len(list) != 2 {
			t.Fatalf("WorktreeList = %#v", list)
		}
		if !samePath(t, list[0].Path, dir) || list[0].Branch != "main" || list[0].Head != head {
			t.Fatalf("main entry = %#v", list[0])
		}
		if !samePath(t, list[1].Path, wt) || list[1].Branch != "lane" || list[1].Head != head {
			t.Fatalf("lane entry = %#v", list[1])
		}
		if !samePath(t, must(TopLevel(wt)), wt) {
			t.Fatalf("TopLevel(worktree) = %q", must(TopLevel(wt)))
		}
		gitDir := must(AbsoluteGitDir(wt))
		if !filepath.IsAbs(filepath.FromSlash(gitDir)) || !strings.Contains(filepath.ToSlash(gitDir), "/worktrees/") {
			t.Fatalf("AbsoluteGitDir = %q", gitDir)
		}
		if err := RemoveWorktree(dir, wt); err != nil {
			t.Fatal(err)
		}
		if list := must(WorktreeList(dir)); len(list) != 1 {
			t.Fatalf("WorktreeList after remove = %#v", list)
		}
		if !BranchExists(dir, "lane") {
			t.Fatal("RemoveWorktree deleted the branch")
		}
	})

	t.Run("RemoveWorktree refuses a dirty worktree", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		wt := filepath.Join(t.TempDir(), "lane")
		if err := AddWorktreeDetached(dir, wt, "HEAD"); err != nil {
			t.Fatal(err)
		}
		if list := must(WorktreeList(dir)); len(list) != 2 || list[1].Branch != "" {
			t.Fatalf("detached entry = %#v", list)
		}
		writeFile(t, filepath.Join(wt, "dirty.txt"), "dirty\n")
		err := RemoveWorktree(dir, wt)
		var gerr *GitError
		if !errors.As(err, &gerr) || !strings.HasPrefix(err.Error(), "git worktree remove ") {
			t.Fatalf("RemoveWorktree(dirty) = %v", err)
		}
		if list := must(WorktreeList(dir)); len(list) != 2 {
			t.Fatalf("dirty worktree was removed: %#v", list)
		}
		if err := RemoveWorktreeForce(dir, wt); err != nil {
			t.Fatal(err)
		}
		if list := must(WorktreeList(dir)); len(list) != 1 {
			t.Fatalf("WorktreeList after forced remove = %#v", list)
		}
	})

	t.Run("AddWorktreeReset moves its branch", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		first := commitFile(t, dir, "a.txt", "a\n", "first")
		if err := SetBranch(dir, "lane", first); err != nil {
			t.Fatal(err)
		}
		second := commitFile(t, dir, "b.txt", "b\n", "second")
		wt := filepath.Join(t.TempDir(), "lane")
		if err := AddWorktreeReset(dir, wt, "lane", second); err != nil {
			t.Fatal(err)
		}
		if got := must(RevParse(dir, "lane")); got != second {
			t.Fatalf("lane = %s, want %s", got, second)
		}
		if got := must(HeadSha(wt)); got != second {
			t.Fatalf("worktree HEAD = %s", got)
		}
	})

	t.Run("AddWorktreeForBranch checks out an existing branch, and prune forgets a deleted one", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		first := commitFile(t, dir, "a.txt", "a\n", "first")
		if err := SetBranch(dir, "lane", first); err != nil {
			t.Fatal(err)
		}
		wt := filepath.Join(t.TempDir(), "lane")
		if err := AddWorktreeForBranch(dir, wt, "lane"); err != nil {
			t.Fatal(err)
		}
		if got := must(CurrentBranch(wt)); got != "lane" {
			t.Fatalf("CurrentBranch(worktree) = %q", got)
		}
		if err := RemoveWorktreeForce(dir, wt); err != nil {
			t.Fatal(err)
		}
		if err := PruneWorktrees(dir); err != nil {
			t.Fatal(err)
		}
		if list := must(WorktreeList(dir)); len(list) != 1 {
			t.Fatalf("WorktreeList = %#v", list)
		}
	})
}
