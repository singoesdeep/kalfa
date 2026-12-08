package state

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/git"
)

// Ports tests/statedir.test.ts.
//
// The detached-launch regression: the documented way to start an unattended
// run redirects stdout and stderr into `.kalfa/`, which means the operator
// creates that directory — and its first two files — before Kalfa has ever
// run in the repository. Kalfa's own operator logs are not the user's
// uncommitted work.

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// newRepo is the beforeEach: a repository in a temp directory with one
// committed file. Signing and line-ending conversion are pinned off so a
// global git config cannot change the outcome.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "config", "user.email", "test@example.com")
	gitRun(t, dir, "config", "user.name", "Test")
	gitRun(t, dir, "config", "commit.gpgsign", "false")
	gitRun(t, dir, "config", "core.autocrlf", "false")
	writeFile(t, filepath.Join(dir, "seed.txt"), "seed\n")
	gitRun(t, dir, "add", ".")
	gitRun(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o777); err != nil {
		t.Fatal(err)
	}
}

func statusLines(t *testing.T, dir string) []string {
	t.Helper()
	lines, err := git.StatusLines(dir)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func isClean(t *testing.T, dir string) bool {
	t.Helper()
	clean, err := git.IsClean(dir)
	if err != nil {
		t.Fatal(err)
	}
	return clean
}

func mustEnsure(t *testing.T, dir string) string {
	t.Helper()
	out, err := EnsureStateDir(dir, StateDir)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEnsureStateDir(t *testing.T) {
	t.Run("leaves the tree clean when the operator redirected logs into .kalfa first", func(t *testing.T) {
		dir := newRepo(t)
		// Exactly the documented Start-Process / nohup sequence: make the
		// directory so redirection has a destination, then let the files appear.
		mkdirAll(t, filepath.Join(dir, ".kalfa"))
		writeFile(t, filepath.Join(dir, ".kalfa", "run.log"), "")
		writeFile(t, filepath.Join(dir, ".kalfa", "run.err"), "")
		if isClean(t, dir) {
			t.Fatal("tree is clean before EnsureStateDir")
		}

		mustEnsure(t, dir)

		if got := statusLines(t, dir); len(got) != 0 {
			t.Fatalf("status = %q, want none", got)
		}
		if !isClean(t, dir) {
			t.Fatal("tree is not clean")
		}
	})

	t.Run("repairs an ignore file that does not actually ignore anything", func(t *testing.T) {
		dir := newRepo(t)
		mkdirAll(t, filepath.Join(dir, ".kalfa"))
		writeFile(t, filepath.Join(dir, ".kalfa", ".gitignore"), "# nothing here\n")
		writeFile(t, filepath.Join(dir, ".kalfa", "run.log"), "output\n")

		mustEnsure(t, dir)

		if got := readFile(t, filepath.Join(dir, ".kalfa", ".gitignore")); !strings.Contains(got, "*") {
			t.Fatalf(".gitignore = %q, want it to contain *", got)
		}
		if !isClean(t, dir) {
			t.Fatal("tree is not clean")
		}
	})

	t.Run("does not touch an ignore file that already works", func(t *testing.T) {
		dir := newRepo(t)
		path := filepath.Join(dir, ".kalfa", ".gitignore")
		mustEnsure(t, dir)
		writeFile(t, path, "# hand-edited\n*\n!keep-me.json\n")

		mustEnsure(t, dir)

		if got := readFile(t, path); !strings.Contains(got, "!keep-me.json") {
			t.Fatalf(".gitignore = %q, want the hand edit kept", got)
		}
	})

	t.Run("still reports the user's own uncommitted work", func(t *testing.T) {
		dir := newRepo(t)
		mustEnsure(t, dir)
		writeFile(t, filepath.Join(dir, "mine.txt"), "unfinished\n")

		var paths []string
		for _, l := range statusLines(t, dir) {
			paths = append(paths, l[3:])
		}
		if !reflect.DeepEqual(paths, []string{"mine.txt"}) {
			t.Fatalf("status paths = %q, want [mine.txt]", paths)
		}
	})
}

func TestIsStatePath(t *testing.T) {
	t.Run("recognises the state directory in either slash style", func(t *testing.T) {
		for _, p := range []string{`.kalfa/run.err`, `.kalfa\runs\20260816-155225\artifacts\T1\1\diff.patch`, `.kalfa`} {
			if !IsStatePath(p, StateDir) {
				t.Errorf("IsStatePath(%q) = false, want true", p)
			}
		}
	})

	t.Run("does not catch a path that merely starts with the same letters", func(t *testing.T) {
		for _, p := range []string{".kalfa-notes/file.txt", "src/.kalfa.ts"} {
			if IsStatePath(p, StateDir) {
				t.Errorf("IsStatePath(%q) = true, want false", p)
			}
		}
	})
}

func TestIsStateEntry(t *testing.T) {
	ptr := func(s string) *string { return &s }

	// Review finding 20261203-134720:F1.7:1: status entries are raw git paths,
	// where `/` is the only separator and `\` is part of a file name.
	t.Run("does not treat a root file named with a backslash as inside the state directory", func(t *testing.T) {
		if IsStateEntry(`.kalfa\SPEC.md`, nil, StateDir) {
			t.Error(`.kalfa\SPEC.md is a state entry`)
		}
		if IsStateEntry(".kalfa/SPEC.md", ptr(`.kalfa\SPEC.md`), StateDir) {
			t.Error(`rename from .kalfa\SPEC.md is a state entry`)
		}
	})

	t.Run("still recognises entries wholly inside the state directory", func(t *testing.T) {
		if !IsStateEntry(".kalfa/run.err", nil, StateDir) {
			t.Error(".kalfa/run.err is not a state entry")
		}
		if !IsStateEntry(".kalfa/new.json", ptr(".kalfa/old.json"), StateDir) {
			t.Error("rename inside .kalfa is not a state entry")
		}
		if IsStateEntry(".kalfa/SPEC.md", ptr("docs/SPEC.md"), StateDir) {
			t.Error("rename from docs/SPEC.md is a state entry")
		}
	})
}

func TestRunDir(t *testing.T) {
	t.Run("gives each run its own directory, inside the ignored state directory", func(t *testing.T) {
		dir := newRepo(t)
		first, err := RunDir(dir, "20260816-155225", StateDir)
		if err != nil {
			t.Fatal(err)
		}
		second, err := RunDir(dir, "20260816-181500", StateDir)
		if err != nil {
			t.Fatal(err)
		}

		if first == second {
			t.Fatalf("both runs got %q", first)
		}
		if got := RepoRelative(dir, first); got != ".kalfa/runs/20260816-155225" {
			t.Fatalf("RepoRelative = %q", got)
		}
		// Artifacts must never show up as the user's dirty tree either.
		writeFile(t, filepath.Join(first, "scratch.txt"), "x")
		if !isClean(t, dir) {
			t.Fatal("tree is not clean")
		}
	})
}

// The cases below are not in statedir.test.ts: they pin the exact ignore
// body and Node's path.relative edge cases.
func TestStateDirGoPort(t *testing.T) {
	t.Run("writes the TypeScript ignore body", func(t *testing.T) {
		dir := t.TempDir()
		got := mustEnsure(t, dir)
		if got != filepath.Join(dir, ".kalfa") {
			t.Fatalf("EnsureStateDir = %q", got)
		}
		if body := readFile(t, filepath.Join(got, ".gitignore")); body != "# Kalfa run state. Not part of your project.\n*\n" {
			t.Fatalf(".gitignore = %q", body)
		}
	})

	t.Run("keeps an ignore file whose star line has JavaScript whitespace around it", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, ".kalfa", ".gitignore")
		mkdirAll(t, filepath.Dir(path))
		body := "# mine\r\n\xef\xbb\xbf * \r\n"
		writeFile(t, path, body)
		mustEnsure(t, dir)
		if got := readFile(t, path); got != body {
			t.Fatalf(".gitignore = %q, want it untouched", got)
		}
	})

	t.Run("repoRelative follows path.relative", func(t *testing.T) {
		dir := t.TempDir()
		if got := RepoRelative(dir, dir); got != "" {
			t.Errorf("same directory = %q, want empty", got)
		}
		if got := RepoRelative(dir, filepath.Join(dir, "a", "b.txt")); got != "a/b.txt" {
			t.Errorf("nested = %q, want a/b.txt", got)
		}
		if got := RepoRelative(filepath.Join(dir, "a"), filepath.Join(dir, "b")); got != "../b" {
			t.Errorf("sibling = %q, want ../b", got)
		}
	})
}
