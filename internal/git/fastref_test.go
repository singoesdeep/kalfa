package git

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The file reads of fastref.go must give exactly what the git command they
// replace gives (ADR 0301). Each check below runs that git command itself
// and compares, and the plain cases also check that the read answered
// without git.

// errText is an error's message, or "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// sameAsGit fails unless got and gotErr are what git args prints in cwd.
func sameAsGit(t *testing.T, what, cwd, got string, gotErr error, args ...string) {
	t.Helper()
	want, wantErr := run(args, cwd)
	if got != want || errText(gotErr) != errText(wantErr) {
		t.Fatalf("%s = %q, %q; git %s = %q, %q", what, got, errText(gotErr), strings.Join(args, " "), want, errText(wantErr))
	}
}

// checkReads compares HeadSha, HasCommits, CurrentBranch, TopLevel and
// HeadTreeHash in cwd with git.
func checkReads(t *testing.T, cwd string) {
	t.Helper()
	sha, err := HeadSha(cwd)
	sameAsGit(t, "HeadSha", cwd, sha, err, "rev-parse", "HEAD")
	if _, err := run([]string{"rev-parse", "HEAD"}, cwd); HasCommits(cwd) != (err == nil) {
		t.Fatalf("HasCommits = %v, git rev-parse HEAD error = %v", HasCommits(cwd), err)
	}
	branch, err := CurrentBranch(cwd)
	sameAsGit(t, "CurrentBranch", cwd, branch, err, "rev-parse", "--abbrev-ref", "HEAD")
	top, err := TopLevel(cwd)
	sameAsGit(t, "TopLevel", cwd, top, err, "rev-parse", "--show-toplevel")
	tree, err := HeadTreeHash(cwd)
	sameAsGit(t, "HeadTreeHash", cwd, tree, err, "rev-parse", "HEAD^{tree}")
}

// checkBranchExists compares BranchExists(cwd, name) with git.
func checkBranchExists(t *testing.T, cwd, name string) bool {
	t.Helper()
	_, err := run([]string{"rev-parse", "--verify", "refs/heads/" + name}, cwd)
	got := BranchExists(cwd, name)
	if got != (err == nil) {
		t.Fatalf("BranchExists(%q) = %v, git rev-parse --verify error = %v", name, got, err)
	}
	return got
}

// expectFast fails unless every read answered from the files in cwd.
func expectFast(t *testing.T, cwd string) {
	t.Helper()
	if _, ok := fastHeadSha(cwd); !ok {
		t.Fatal("HeadSha went to git")
	}
	if _, ok := fastCurrentBranch(cwd); !ok {
		t.Fatal("CurrentBranch went to git")
	}
	if _, ok := fastTopLevel(cwd); !ok {
		t.Fatal("TopLevel went to git")
	}
	if _, ok := fastHeadTreeHash(cwd); !ok {
		t.Fatal("HeadTreeHash went to git")
	}
}

func TestFastRefReads(t *testing.T) {
	t.Parallel()

	t.Run("a plain repository on a branch", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		expectFast(t, dir)
		checkReads(t, dir)
		if got := must(CurrentBranch(dir)); got != "main" {
			t.Fatalf("CurrentBranch = %q", got)
		}
	})

	t.Run("a branch name with slashes", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		gitIn(t, dir, "checkout", "-q", "-b", "kalfa/20261211-180704")
		expectFast(t, dir)
		checkReads(t, dir)
	})

	t.Run("a subdirectory of the work tree goes to git", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "sub/a.txt", "a\n", "first")
		sub := filepath.Join(dir, "sub")
		if _, ok := fastHeadSha(sub); ok {
			t.Fatal("HeadSha answered from the files in a subdirectory")
		}
		checkReads(t, sub)
	})

	t.Run("a linked worktree", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		wt := filepath.Join(t.TempDir(), "wt")
		gitIn(t, dir, "worktree", "add", "-q", "-b", "lane", wt)
		commitFile(t, wt, "b.txt", "b\n", "second")
		expectFast(t, wt)
		checkReads(t, wt)
		checkReads(t, dir)
		if got := must(CurrentBranch(wt)); got != "lane" {
			t.Fatalf("CurrentBranch = %q", got)
		}
		if !checkBranchExists(t, wt, "lane") || !checkBranchExists(t, wt, "main") {
			t.Fatal("BranchExists in the worktree misses a branch")
		}
	})

	t.Run("a detached HEAD", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		gitIn(t, dir, "checkout", "-q", "--detach")
		expectFast(t, dir)
		checkReads(t, dir)
		if got := must(CurrentBranch(dir)); got != "HEAD" {
			t.Fatalf("CurrentBranch = %q", got)
		}
	})

	t.Run("packed refs and packed objects go to git", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		gitIn(t, dir, "branch", "side")
		gitIn(t, dir, "gc", "-q")
		if _, ok := fastHeadSha(dir); ok {
			t.Fatal("HeadSha answered from the files with HEAD's branch packed")
		}
		checkReads(t, dir)
		checkBranchExists(t, dir, "main")
		checkBranchExists(t, dir, "side")
		checkBranchExists(t, dir, "missing")
		// A new, loose branch at the packed commit: the tree read goes to
		// git.
		gitIn(t, dir, "checkout", "-q", "-b", "fresh")
		if _, ok := fastHeadSha(dir); !ok {
			t.Fatal("HeadSha went to git with a loose branch")
		}
		if _, ok := fastHeadTreeHash(dir); ok {
			t.Fatal("HeadTreeHash answered from the files with HEAD's commit packed")
		}
		checkReads(t, dir)
	})

	t.Run("an unborn branch", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		checkReads(t, dir)
		if HasCommits(dir) {
			t.Fatal("HasCommits = true before the first commit")
		}
	})

	t.Run("a tag named like the branch", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		gitIn(t, dir, "tag", "main")
		if _, ok := fastCurrentBranch(dir); ok {
			t.Fatal("CurrentBranch answered from the files with an ambiguous name")
		}
		checkReads(t, dir)
		if got := must(CurrentBranch(dir)); got != "heads/main" {
			t.Fatalf("CurrentBranch = %q", got)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		checkReads(t, dir)
		checkBranchExists(t, dir, "main")
	})

	t.Run("a work tree reached through a link", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		link := filepath.Join(t.TempDir(), "link")
		if runtime.GOOS == "windows" {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, dir).CombinedOutput(); err != nil {
				t.Fatalf("mklink /J: %v %s", err, out)
			}
		} else if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		checkReads(t, link)
		if must(TopLevel(link)) != must(TopLevel(dir)) {
			t.Fatal("TopLevel through the link differs from the real path's")
		}
	})

	t.Run("core.worktree in the config goes to git", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		other := t.TempDir()
		gitIn(t, dir, "config", "core.worktree", other)
		if _, ok := fastTopLevel(dir); ok {
			t.Fatal("TopLevel answered from the files with core.worktree set")
		}
		top, err := TopLevel(dir)
		sameAsGit(t, "TopLevel", dir, top, err, "rev-parse", "--show-toplevel")
	})

	t.Run("BranchExists", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		gitIn(t, dir, "branch", "kalfa/one")
		gitIn(t, dir, "tag", "refs/heads/tagged")
		for _, c := range []struct {
			name string
			want bool
			fast bool
		}{
			{"main", true, true},
			{"kalfa/one", true, true},
			{"missing", false, true},
			{"kalfa/missing", false, true},
			// refs/heads/kalfa is a directory: git decides.
			{"kalfa", false, false},
			// The lookup rules find refs/tags/refs/heads/tagged.
			{"tagged", true, false},
			{"bad..name", false, false},
			{"bad name", false, false},
		} {
			if got := checkBranchExists(t, dir, c.name); got != c.want {
				t.Fatalf("BranchExists(%q) = %v, want %v", c.name, got, c.want)
			}
			if _, ok := fastBranchExists(dir, c.name); ok != c.fast {
				t.Fatalf("BranchExists(%q) answered from the files = %v, want %v", c.name, ok, c.fast)
			}
		}
	})

	t.Run("PruneWorktrees skips git only without a worktrees directory", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		if !fastPruneWorktreesIsNoop(dir) {
			t.Fatal("prune went to git with no worktrees")
		}
		if err := PruneWorktrees(dir); err != nil {
			t.Fatal(err)
		}
		wt := filepath.Join(t.TempDir(), "wt")
		gitIn(t, dir, "worktree", "add", "-q", "-b", "lane", wt)
		if fastPruneWorktreesIsNoop(dir) {
			t.Fatal("prune skipped git with a worktree registered")
		}
		if err := os.RemoveAll(wt); err != nil {
			t.Fatal(err)
		}
		if err := PruneWorktrees(dir); err != nil {
			t.Fatal(err)
		}
		if out := gitIn(t, dir, "worktree", "list", "--porcelain"); strings.Contains(out, "lane") {
			t.Fatalf("the deleted worktree is still listed:\n%s", out)
		}
	})
}

func TestCommitAllCommitsFirst(t *testing.T) {
	t.Parallel()

	t.Run("a merge with nothing staged is not committed", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		gitIn(t, dir, "checkout", "-q", "-b", "side")
		commitFile(t, dir, "b.txt", "b\n", "side")
		gitIn(t, dir, "checkout", "-q", "main")
		head := gitIn(t, dir, "rev-parse", "HEAD")
		gitIn(t, dir, "merge", "-q", "--no-commit", "-s", "ours", "side")
		if commitFailsWhenNothingStaged(dir) {
			t.Fatal("CommitAll would commit first during a merge")
		}
		if sha := must(CommitAll(dir, "nothing")); sha != "" {
			t.Fatalf("CommitAll = %q, want empty", sha)
		}
		if got := gitIn(t, dir, "rev-parse", "HEAD"); got != head {
			t.Fatalf("HEAD moved to %s", got)
		}
	})

	t.Run("a commit that fails with work staged reports the commit's error", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		if !commitFailsWhenNothingStaged(dir) {
			t.Fatal("CommitAll would check first in a plain repository")
		}
		writeFile(t, filepath.Join(dir, "b.txt"), "b\n")
		// A held HEAD lock lets git add run and makes git commit fail.
		lock := filepath.Join(dir, ".git", "HEAD.lock")
		writeFile(t, lock, "")
		_, err := CommitAll(dir, "second")
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		var gerr *GitError
		if !errors.As(err, &gerr) || !strings.HasPrefix(err.Error(), "git commit --no-verify -m second failed: ") {
			t.Fatalf("err = %#v, want the commit's GitError", err)
		}
		if got := gitIn(t, dir, "diff", "--cached", "--name-only"); got != "b.txt" {
			t.Fatalf("staged = %q", got)
		}
	})

	t.Run("a work tree with submodules checks before committing", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		head := commitFile(t, dir, ".gitmodules", "", "first")
		if commitFailsWhenNothingStaged(dir) {
			t.Fatal("CommitAll would commit first with a .gitmodules file")
		}
		if sha := must(CommitAll(dir, "nothing")); sha != "" {
			t.Fatalf("CommitAll = %q, want empty", sha)
		}
		if got := gitIn(t, dir, "rev-parse", "HEAD"); got != head {
			t.Fatalf("HEAD moved to %s", got)
		}
	})

	t.Run("nothing staged in a plain repository is not committed", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		head := commitFile(t, dir, "a.txt", "a\n", "first")
		if sha := must(CommitAll(dir, "nothing")); sha != "" {
			t.Fatalf("CommitAll = %q, want empty", sha)
		}
		if got := gitIn(t, dir, "rev-parse", "HEAD"); got != head {
			t.Fatalf("HEAD moved to %s", got)
		}
	})
}
