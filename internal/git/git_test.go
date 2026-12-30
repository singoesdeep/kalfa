package git

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// No TypeScript test drives these functions directly (the runner tests do),
// so these are Go tests against real git.

func TestIsRepoAndHasCommits(t *testing.T) {
	t.Parallel()
	t.Run("IsRepo inside and outside a repository", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		if !IsRepo(dir) {
			t.Fatal("IsRepo(repo) = false")
		}
		outside := t.TempDir()
		// A temp directory might sit inside some repository; only assert
		// when git itself says it does not.
		if exec.Command("git", "-C", outside, "rev-parse").Run() != nil && IsRepo(outside) {
			t.Fatal("IsRepo(outside) = true")
		}
	})

	t.Run("HasCommits before and after the first commit", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		if HasCommits(dir) {
			t.Fatal("HasCommits before the first commit = true")
		}
		commitFile(t, dir, "a.txt", "a\n", "first")
		if !HasCommits(dir) {
			t.Fatal("HasCommits after the first commit = false")
		}
		if got := must(CurrentBranch(dir)); got != "main" {
			t.Fatalf("CurrentBranch = %q", got)
		}
	})
}

func TestCommitAll(t *testing.T) {
	t.Parallel()
	t.Run("returns the new sha", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		writeFile(t, filepath.Join(dir, "b.txt"), "b\n")
		sha := must(CommitAll(dir, "add b"))
		if sha == "" || sha != gitIn(t, dir, "rev-parse", "HEAD") {
			t.Fatalf("CommitAll = %q", sha)
		}
		if got := must(CommitSubject(dir, sha)); got != "add b" {
			t.Fatalf("CommitSubject = %q", got)
		}
	})

	t.Run("returns nothing on a clean tree", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		head := commitFile(t, dir, "a.txt", "a\n", "first")
		if sha := must(CommitAll(dir, "nothing")); sha != "" {
			t.Fatalf("CommitAll = %q, want empty", sha)
		}
		if got := must(HeadSha(dir)); got != head {
			t.Fatalf("HEAD moved to %s", got)
		}
	})
}

func TestCommitFiles(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	commitFile(t, dir, "a.txt", "a\n", "first")
	writeFile(t, filepath.Join(dir, "gen.txt"), "generated\n")
	writeFile(t, filepath.Join(dir, "other.txt"), "other\n")
	sha := must(CommitFiles(dir, []string{"gen.txt"}, "generated"))
	if got := must(FilesIn(dir, sha)); !equalStrings(got, []string{"gen.txt"}) {
		t.Fatalf("FilesIn = %q", got)
	}
	if got := must(PendingFiles(dir)); !equalStrings(got, []string{"other.txt"}) {
		t.Fatalf("PendingFiles = %q", got)
	}
}

func TestStashAll(t *testing.T) {
	t.Parallel()
	t.Run("leaves a clean tree and returns a sha", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		writeFile(t, filepath.Join(dir, "a.txt"), "changed\n")
		writeFile(t, filepath.Join(dir, "new.txt"), "untracked\n")
		sha := must(StashAll(dir, "kalfa: parked"))
		if sha == "" || sha != gitIn(t, dir, "rev-parse", "stash@{0}") {
			t.Fatalf("StashAll = %q", sha)
		}
		if !must(IsClean(dir)) {
			t.Fatal("tree is not clean after StashAll")
		}
	})

	t.Run("returns nothing on a clean tree", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		if sha := must(StashAll(dir, "nothing")); sha != "" {
			t.Fatalf("StashAll = %q, want empty", sha)
		}
	})
}

func TestFilesChangedSince(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	base := commitFile(t, dir, "a.txt", "a\n", "first")
	commitFile(t, dir, "b.txt", "b\n", "second")
	writeFile(t, filepath.Join(dir, "a.txt"), "changed\n")
	writeFile(t, filepath.Join(dir, "sub", "new.txt"), "untracked\n")
	got := must(FilesChangedSince(dir, base))
	if !equalStrings(got, []string{"a.txt", "b.txt", "sub/new.txt"}) {
		t.Fatalf("FilesChangedSince = %q", got)
	}
	if got := must(ChangedFiles(dir, base)); !equalStrings(got, []string{"b.txt"}) {
		t.Fatalf("ChangedFiles = %q", got)
	}
	if got := must(DiffStat(dir, base)); !strings.Contains(got, "b.txt") {
		t.Fatalf("DiffStat = %q", got)
	}
}

func TestPendingDiff(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	commitFile(t, dir, "a.txt", "a\n", "first")
	// An astral character is two UTF-16 units: lengths are not bytes or runes.
	writeFile(t, filepath.Join(dir, "a.txt"), strings.Repeat("😀 ü ", 40)+"\n")

	full := must(PendingDiff(dir, DefaultPendingDiffMaxChars))
	if !strings.HasPrefix(full, "diff --git a/a.txt b/a.txt") || strings.Contains(full, "truncated") {
		t.Fatalf("PendingDiff = %q", full)
	}
	units := len(utf16.Encode([]rune(full)))
	if units == len(full) || units == len([]rune(full)) {
		t.Fatalf("test diff does not tell UTF-16 units apart: %d", units)
	}

	// The subtests share the parent's repository and run in order.
	t.Run("past maxChars ends with the truncation line", func(t *testing.T) {
		const maxChars = 50
		got := must(PendingDiff(dir, maxChars))
		want := jsstr.Slice(full, 0, maxChars) + "\n[... " + strconv.Itoa(units-maxChars) + " characters truncated ...]"
		if got != want {
			t.Fatalf("PendingDiff = %q, want %q", got, want)
		}
	})

	t.Run("at exactly its length is not cut", func(t *testing.T) {
		if got := must(PendingDiff(dir, units)); got != full {
			t.Fatalf("PendingDiff = %q", got)
		}
	})

	if got := must(PendingDiffStat(dir)); !strings.Contains(got, "a.txt") {
		t.Fatalf("PendingDiffStat = %q", got)
	}
}

// git output is decoded as Node's execFileSync with encoding 'utf8' decodes
// it: one U+FFFD per invalid sequence, so two adjacent Latin-1 bytes are two.
func TestPendingDiffDecodesInvalidUTF8LikeNode(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	commitFile(t, dir, "latin1.txt", "a\n", "first")
	writeFile(t, filepath.Join(dir, "latin1.txt"), "caf\xe9\xe9 \xe2\x82!\n")

	full := must(PendingDiff(dir, DefaultPendingDiffMaxChars))
	if want := "+caf\uFFFD\uFFFD \uFFFD!"; !strings.Contains(full, want) {
		t.Fatalf("PendingDiff = %q, want it to contain %q", full, want)
	}
}

// TestGitError is not parallel: its last subtest sets PATH with t.Setenv,
// which is process-wide and panics under a parallel test.
func TestGitError(t *testing.T) {
	t.Run("a failing command carries its args and trimmed stderr", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		_, err := RevParse(dir, "no-such-ref")
		var gerr *GitError
		if !errors.As(err, &gerr) {
			t.Fatalf("err = %#v, want *GitError", err)
		}
		msg := err.Error()
		if !strings.HasPrefix(msg, "git rev-parse ") || !strings.Contains(msg, " failed: ") {
			t.Fatalf("message = %q", msg)
		}
		cmd := exec.Command("git", "rev-parse", "no-such-ref")
		cmd.Dir = dir
		var stderr strings.Builder
		cmd.Stderr = &stderr
		_ = cmd.Run()
		if want := "git rev-parse no-such-ref failed: " + jsstr.Trim(stderr.String()); msg != want {
			t.Fatalf("message = %q, want %q", msg, want)
		}
	})

	t.Run("VerifyCommit fails on a missing rev", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		_, err := VerifyCommit(dir, "no-such-ref")
		var gerr *GitError
		if !errors.As(err, &gerr) {
			t.Fatalf("err = %#v, want *GitError", err)
		}
		// --quiet: git ran and printed nothing, and the empty stderr is used.
		if want := "git rev-parse --verify --quiet no-such-ref^{commit} failed: "; err.Error() != want {
			t.Fatalf("message = %q, want %q", err.Error(), want)
		}
		head := must(HeadSha(dir))
		if got := must(VerifyCommit(dir, "HEAD")); got != head {
			t.Fatalf("VerifyCommit(HEAD) = %q", got)
		}
	})

	// Not parallel: t.Setenv changes PATH for the whole process.
	t.Run("git that cannot start reports the Go error", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("PATH", dir)
		_, err := HeadSha(dir)
		var gerr *GitError
		if !errors.As(err, &gerr) {
			t.Fatalf("err = %#v, want *GitError", err)
		}
		_, lookErr := exec.LookPath("git")
		if lookErr == nil {
			t.Fatal("git still found with an empty PATH")
		}
		if want := "git rev-parse HEAD failed: " + jsstr.Trim(lookErr.Error()); err.Error() != want {
			t.Fatalf("message = %q, want %q", err.Error(), want)
		}
	})
}

// newDivergedRepo has main and feature both changing f.txt from base.
func newDivergedRepo(t *testing.T, conflicting bool) (dir, base string) {
	t.Helper()
	dir = newRepo(t)
	base = commitFile(t, dir, "f.txt", "base\n", "base")
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	commitFile(t, dir, "f.txt", "feature\n", "feature")
	gitIn(t, dir, "checkout", "-q", "main")
	if conflicting {
		commitFile(t, dir, "f.txt", "main\n", "main")
	} else {
		commitFile(t, dir, "g.txt", "main\n", "main")
	}
	gitIn(t, dir, "checkout", "-q", "feature")
	return dir, base
}

func TestRebaseOnto(t *testing.T) {
	t.Parallel()
	t.Run("replays the branch onto its target", func(t *testing.T) {
		t.Parallel()
		dir, _ := newDivergedRepo(t, false)
		res := RebaseOnto(dir, "main")
		if !res.OK || len(res.Files) != 0 || res.Conflict != "" {
			t.Fatalf("RebaseOnto = %#v", res)
		}
		if !IsAncestor(dir, "main", "feature") {
			t.Fatal("main is not an ancestor of feature after the rebase")
		}
	})

	t.Run("reports a conflict and leaves the branch as it was", func(t *testing.T) {
		t.Parallel()
		dir, _ := newDivergedRepo(t, true)
		tip := must(RevParse(dir, "feature"))
		res := RebaseOnto(dir, "main")
		if res.OK {
			t.Fatal("RebaseOnto OK on a conflict")
		}
		if !equalStrings(res.Files, []string{"f.txt"}) {
			t.Fatalf("Files = %q", res.Files)
		}
		if !strings.Contains(res.Conflict, "<<<<<<<") {
			t.Fatalf("Conflict = %q", res.Conflict)
		}
		if got := must(RevParse(dir, "feature")); got != tip {
			t.Fatalf("feature moved from %s to %s", tip, got)
		}
		if got := must(CurrentBranch(dir)); got != "feature" {
			t.Fatalf("CurrentBranch = %q after the abort", got)
		}
		if !must(IsClean(dir)) {
			t.Fatal("tree is dirty after the abort")
		}
	})
}

func TestMergeFastForward(t *testing.T) {
	t.Parallel()
	t.Run("refuses a non-fast-forward", func(t *testing.T) {
		t.Parallel()
		dir, _ := newDivergedRepo(t, false)
		gitIn(t, dir, "checkout", "-q", "main")
		tip := must(HeadSha(dir))
		err := MergeFastForward(dir, "feature")
		var gerr *GitError
		if !errors.As(err, &gerr) || !strings.HasPrefix(err.Error(), "git -c core.hooksPath=") {
			t.Fatalf("err = %v", err)
		}
		if got := must(HeadSha(dir)); got != tip {
			t.Fatal("main moved")
		}
	})

	t.Run("moves forward to a descendant", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		gitIn(t, dir, "checkout", "-q", "-b", "lane")
		next := commitFile(t, dir, "b.txt", "b\n", "second")
		gitIn(t, dir, "checkout", "-q", "main")
		if err := MergeFastForward(dir, "lane"); err != nil {
			t.Fatal(err)
		}
		if got := must(HeadSha(dir)); got != next {
			t.Fatalf("HEAD = %s, want %s", got, next)
		}
	})
}

func TestRevertCommitAndFilesIn(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	commitFile(t, dir, "a.txt", "a\n", "first")
	writeFile(t, filepath.Join(dir, "b.txt"), "b\n")
	writeFile(t, filepath.Join(dir, "a.txt"), "changed\n")
	sha := must(CommitAll(dir, "second"))
	if got := must(FilesIn(dir, sha)); !equalStrings(got, []string{"a.txt", "b.txt"}) {
		t.Fatalf("FilesIn = %q", got)
	}
	revert := must(RevertCommit(dir, sha, "revert second"))
	if revert == sha || revert != must(HeadSha(dir)) {
		t.Fatalf("RevertCommit = %q", revert)
	}
	if got := must(CommitSubject(dir, revert)); got != "revert second" {
		t.Fatalf("subject = %q", got)
	}
	if got := must(ShowHead(dir, "a.txt")); got != "a" {
		t.Fatalf("a.txt = %q", got)
	}
	if InHead(dir, "b.txt") {
		t.Fatal("b.txt still in HEAD after the revert")
	}
}

func TestIsAncestor(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	first := commitFile(t, dir, "a.txt", "a\n", "first")
	second := commitFile(t, dir, "b.txt", "b\n", "second")
	if !IsAncestor(dir, first, second) {
		t.Fatal("IsAncestor(first, second) = false")
	}
	if IsAncestor(dir, second, first) {
		t.Fatal("IsAncestor(second, first) = true")
	}
}

func TestHeadPaths(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	commitFile(t, dir, filepath.Join("sub", "dir", "f.txt"), "content\n", "first")

	// The subtests share the parent's repository, and the second edits it,
	// so they run in order.
	t.Run("InHead and ShowHeadAt take a backslash path", func(t *testing.T) {
		if !InHead(dir, `sub\dir\f.txt`) {
			t.Fatal(`InHead(sub\dir\f.txt) = false`)
		}
		if InHead(dir, `sub\dir\missing.txt`) {
			t.Fatal("InHead(missing) = true")
		}
		if got := must(ShowHeadAt(dir, "HEAD", `sub\dir\f.txt`)); got != "content" {
			t.Fatalf("ShowHeadAt = %q", got)
		}
	})

	t.Run("RestoreFromHead puts a file back", func(t *testing.T) {
		writeFile(t, filepath.Join(dir, "sub", "dir", "f.txt"), "edited\n")
		if err := RestoreFromHead(dir, `sub\dir\f.txt`); err != nil {
			t.Fatal(err)
		}
		if !must(IsClean(dir)) {
			t.Fatal("tree is dirty after RestoreFromHead")
		}
	})
}

func TestBranches(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	first := commitFile(t, dir, "a.txt", "a\n", "first")
	second := commitFile(t, dir, "b.txt", "b\n", "second")
	if BranchExists(dir, "lane") {
		t.Fatal("BranchExists before SetBranch")
	}
	if err := SetBranch(dir, "lane", first); err != nil {
		t.Fatal(err)
	}
	if !BranchExists(dir, "lane") || must(RevParse(dir, "lane")) != first {
		t.Fatal("SetBranch did not create lane at first")
	}
	if err := SetBranch(dir, "lane", second); err != nil {
		t.Fatal(err)
	}
	if must(RevParse(dir, "lane")) != second {
		t.Fatal("SetBranch did not move lane")
	}
	if err := DeleteBranch(dir, "lane"); err != nil {
		t.Fatal(err)
	}
	if BranchExists(dir, "lane") {
		t.Fatal("lane exists after DeleteBranch")
	}
	if err := CreateBranch(dir, "run"); err != nil {
		t.Fatal(err)
	}
	if must(CurrentBranch(dir)) != "run" {
		t.Fatal("CreateBranch did not check out run")
	}
	writeFile(t, filepath.Join(dir, "c.txt"), "c\n")
	if must(TreeHash(dir)) == must(HeadTreeHash(dir)) {
		t.Fatal("TreeHash equals HeadTreeHash with a new file")
	}
	third := must(CommitAll(dir, "third"))
	if err := SoftResetTo(dir, second); err != nil {
		t.Fatal(err)
	}
	if must(HeadSha(dir)) != second || must(IsClean(dir)) {
		t.Fatalf("SoftResetTo did not keep the change of %s", third)
	}
}

func TestNoHooksPath(t *testing.T) {
	t.Parallel()
	want := "core.hooksPath=" + filepath.Join(os.TempDir(), "kalfa-no-hooks", strconv.Itoa(os.Getpid()))
	if noHooks[0] != "-c" || noHooks[1] != want {
		t.Fatalf("noHooks = %q, want -c %q", noHooks, want)
	}
}

func TestHeadFiles(t *testing.T) {
	t.Parallel()
	t.Run("lists HEAD, not the index, relative to cwd", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		commitFile(t, dir, "a.txt", "a\n", "first")
		commitFile(t, dir, "sub/deep/ü b.txt", "b\n", "second")
		writeFile(t, filepath.Join(dir, "staged.txt"), "s\n")
		gitIn(t, dir, "add", "--all")
		if got := must(HeadFiles(dir)); !equalStrings(got, []string{"a.txt", "sub/deep/ü b.txt"}) {
			t.Errorf("HeadFiles = %q", got)
		}
		if got := must(HeadFiles(filepath.Join(dir, "sub"))); !equalStrings(got, []string{"deep/ü b.txt"}) {
			t.Errorf("HeadFiles(sub) = %q", got)
		}
	})

	t.Run("is empty without a commit or a repository", func(t *testing.T) {
		t.Parallel()
		for _, dir := range []string{newRepo(t), t.TempDir()} {
			if got, err := HeadFiles(dir); err != nil || len(got) != 0 {
				t.Errorf("HeadFiles = %q, %v", got, err)
			}
		}
	})

	t.Run("is an error in a repository git cannot read", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".git"), "gitdir: nowhere\n")
		if got, err := HeadFiles(dir); err == nil {
			t.Errorf("HeadFiles = %q, want an error", got)
		}
	})
}
