package runner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// tests/worktree.test.ts, describe('worktree: where the run happens').
//
// The cases whose bodies run a Runner are in worktree_test.go: 'never
// switches or edits the user's checkout, and commits land on the run
// branch', 'keeps state in the main checkout and never gives the worktree a
// .kalfa', 'leaves uncommitted user changes out of the run, and in place',
// 'writes BLOCKED.md and parks failed work in the worktree, not the
// checkout'. describe('worktree: setup') is in setup_test.go.
func TestWorktreeWhereTheRunHappens(t *testing.T) {
	t.Parallel()
	t.Run("creates the worktree outside the repository, on the run branch", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		ws := f.prepare(t, "run1", "")

		if ws.Action != "created" {
			t.Fatalf("action = %q", ws.Action)
		}
		if ws.Branch != "kalfa/run1" {
			t.Fatalf("branch = %q", ws.Branch)
		}
		if want := filepath.Join(f.base, ".kalfa-worktrees", "my repo", "run1"); ws.WorkDir != want {
			t.Fatalf("workDir = %q, want %q", ws.WorkDir, want)
		}
		inside, err := IsInside(f.repo, ws.WorkDir)
		if err != nil || inside {
			t.Fatalf("isInside = %v, %v", inside, err)
		}
		if b := gitIn(t, ws.WorkDir, "rev-parse", "--abbrev-ref", "HEAD"); b != "kalfa/run1" {
			t.Fatalf("worktree HEAD = %q", b)
		}
		data, err := os.ReadFile(filepath.Join(ws.WorkDir, "seed.txt"))
		if err != nil || string(data) != "seed\n" {
			t.Fatalf("seed.txt = %q, %v", data, err)
		}
	})

	t.Run("honours isolation.dir, resolved against the repository", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		cfg := mustConfig(t, map[string]any{"isolation": map[string]any{"dir": "../elsewhere"}})
		if got, want := WorktreePathFor(f.repo, cfg.Isolation, "r9"), filepath.Join(f.base, "elsewhere", "r9"); got != want {
			t.Fatalf("worktreePathFor = %q, want %q", got, want)
		}
	})

	t.Run("refuses to write a worktree over a directory that is not one", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		cfg := mustConfig(t, nil)
		target := WorktreePathFor(f.repo, cfg.Isolation, "run1")
		writeFile(t, filepath.Join(target, "unrelated.txt"), "x")

		_, err := PrepareWorktree(PrepareOptions{Repo: f.repo, RunID: "run1", Policy: cfg.Policy, Isolation: cfg.Isolation})
		var wsErr *WorkspaceError
		if !errors.As(err, &wsErr) {
			t.Fatalf("err = %v (%T), want a WorkspaceError", err, err)
		}
		want := target + " exists and is not a git checkout — kalfa will not write a worktree over it.\n" +
			"  Move it aside, or point isolation.dir somewhere else."
		if wsErr.Message != want {
			t.Fatalf("message = %q, want %q", wsErr.Message, want)
		}
	})
}

// tests/worktree.test.ts, describe('worktree: resume').
//
// The cases whose bodies run a Runner are in worktree_test.go: 'reuses the
// existing worktree', 'recreates a deleted worktree from the branch, with
// the earlier commits'.
func TestWorktreeResume(t *testing.T) {
	t.Parallel()
	t.Run("refuses a recorded path that is a checkout of some other branch", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		cfg := mustConfig(t, nil)
		ws := f.prepare(t, "run1", "")
		gitIn(t, ws.WorkDir, "checkout", "-q", "-b", "something-else")

		_, err := PrepareWorktree(PrepareOptions{
			Repo: f.repo, RunID: "run1", Policy: cfg.Policy, Isolation: cfg.Isolation, RecordedPath: ws.WorkDir,
		})
		if err == nil || !regexp.MustCompile(`not of the run branch`).MatchString(err.Error()) {
			t.Fatalf("err = %v", err)
		}
		var wsErr *WorkspaceError
		if !errors.As(err, &wsErr) {
			t.Fatalf("err = %v (%T), want a WorkspaceError", err, err)
		}
		want := ws.WorkDir + " is a checkout of something-else, not of the run branch kalfa/run1.\n" +
			"  Move it aside, or check out kalfa/run1 in it, then resume."
		if wsErr.Message != want {
			t.Fatalf("message = %q, want %q", wsErr.Message, want)
		}
	})
}

// tests/worktree.test.ts, describe('worktree: after the run').
//
// The cases that need what only a Runner produces are in worktree_test.go:
// 'removes the worktree on request and keeps the branch' (the T1: commit on
// the run branch) and 'tells the user where the result is and how to read
// it' (the run record the Runner writes). worktree_test.go also has this
// case with the Runner run first, as the TypeScript does.
func TestWorktreeAfterTheRun(t *testing.T) {
	t.Parallel()
	t.Run("will not remove a worktree with uncommitted work in it", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		ws := f.prepare(t, "run1", "")
		// The TypeScript runs the Runner here first; nothing below depends on
		// what it commits, so the port prepares the worktree only.
		writeFile(t, filepath.Join(ws.WorkDir, "unsaved.txt"), "x")

		if got := RemoveRunWorktree(f.repo, ws.WorkDir); !regexp.MustCompile(`kept the worktree`).MatchString(got) {
			t.Fatalf("removeRunWorktree = %q", got)
		}
		if !exists(filepath.Join(ws.WorkDir, "unsaved.txt")) {
			t.Fatal("unsaved.txt is gone")
		}
	})
}

// Go-only: RemoveRunWorktree and ReviewHints on a worktree no Runner has
// used, with the exact hint lines.
func TestWorktreeAfterTheRunWithoutARunner(t *testing.T) {
	t.Parallel()
	t.Run("removes a clean worktree and keeps the branch", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		ws := f.prepare(t, "run1", "")
		if got := RemoveRunWorktree(f.repo, ws.WorkDir); got != "" {
			t.Fatalf("removeRunWorktree = %q", got)
		}
		if exists(ws.WorkDir) {
			t.Fatal("worktree still there")
		}
		if !git.BranchExists(f.repo, "kalfa/run1") {
			t.Fatal("run branch is gone")
		}
	})

	t.Run("review hints name the worktree, the branch and how to read it", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		ws := f.prepare(t, "run1", "")
		branch, worktree, baseBranch := ws.Branch, ws.WorkDir, f.userBranch
		run := &state.RunRecord{Branch: &branch, Worktree: &worktree, BaseBranch: &baseBranch}

		want := []string{
			"worktree  " + worktree,
			"branch    kalfa/run1  (from " + baseBranch + ")",
			"  git log --oneline " + baseBranch + "..kalfa/run1    what it committed",
			"  git diff " + baseBranch + "...kalfa/run1    everything it changed",
			`  cd "` + worktree + `"    TASKS.md, BLOCKED.md and docs/adr are there`,
		}
		if got := ReviewHints(run, ReviewHintsOptions{}); !reflect.DeepEqual(got, want) {
			t.Fatalf("reviewHints =\n%q\nwant\n%q", got, want)
		}

		kept := false
		removed := []string{
			"worktree  " + worktree + "  (removed — the branch still has everything)",
			"branch    kalfa/run1  (from " + baseBranch + ")",
			"  git log --oneline " + baseBranch + "..kalfa/run1    what it committed",
			"  git diff " + baseBranch + "...kalfa/run1    everything it changed",
		}
		if got := ReviewHints(run, ReviewHintsOptions{Kept: &kept}); !reflect.DeepEqual(got, removed) {
			t.Fatalf("reviewHints kept:false =\n%q\nwant\n%q", got, removed)
		}

		commit := "0123456789abcdef"
		bare := &state.RunRecord{Branch: &branch, BaseCommit: &commit}
		if got := ReviewHints(bare, ReviewHintsOptions{}); !reflect.DeepEqual(got, []string{
			"branch    kalfa/run1  (from 01234567)",
			"  git log --oneline 01234567..kalfa/run1    what it committed",
			"  git diff 01234567...kalfa/run1    everything it changed",
		}) {
			t.Fatalf("reviewHints from a commit = %q", got)
		}
		if got := ReviewHints(&state.RunRecord{}, ReviewHintsOptions{}); got == nil || len(got) != 0 {
			t.Fatalf("reviewHints without a branch = %#v", got)
		}
	})
}

// tests/worktree.test.ts, describe('worktree: config and doctor').
//
// The doctor cases are G4 (internal/doctor): 'doctor reports the mode, and a
// dirty tree only as a warning', 'doctor reports a staged rename of a
// project file into .kalfa/ as a change', 'doctor warns when a lockfile has
// no setup to install it'.
func TestWorktreeConfigAndDoctor(t *testing.T) {
	t.Parallel()
	t.Run("is the default", func(t *testing.T) {
		t.Parallel()
		c := mustConfig(t, nil)
		if c.Isolation.Mode != "worktree" || c.Isolation.Dir != nil || c.Isolation.Setup == nil ||
			len(c.Isolation.Setup) != 0 || !c.Isolation.Keep {
			t.Fatalf("isolation = %+v", c.Isolation)
		}
	})

	t.Run("rejects use_current_branch in worktree mode instead of failing at 3am", func(t *testing.T) {
		t.Parallel()
		_, issues := parseConfig(map[string]any{"policy": map[string]any{"review": false, "use_current_branch": true}})
		if len(issues) == 0 || !regexp.MustCompile(`use_current_branch needs isolation.mode: none`).
			MatchString(validation.FormatValidationErrors(issues)) {
			t.Fatalf("issues = %v", issues)
		}
		_, issues = parseConfig(map[string]any{
			"policy":    map[string]any{"review": false, "use_current_branch": true},
			"isolation": map[string]any{"mode": "none"},
		})
		if len(issues) > 0 {
			t.Fatalf("issues = %v", issues)
		}
	})
}

// Go-only: the containment check sees through a link, as ADR 0054 requires
// of realpathSync.native — on Windows, through a junction, which
// filepath.EvalSymlinks no longer follows (ADR 0209).
func TestIsInsideFollowsLinks(t *testing.T) {
	t.Parallel()
	f := newWorktreeFixture(t)
	link := filepath.Join(f.base, "link to repo")
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", link, f.repo).CombinedOutput()
		if err != nil {
			t.Skipf("mklink /J: %v %s", err, out)
		}
	} else if err := os.Symlink(f.repo, link); err != nil {
		t.Fatal(err)
	}

	inside, err := IsInside(f.repo, filepath.Join(link, "not yet", "run1"))
	if err != nil || !inside {
		t.Fatalf("isInside through a link = %v, %v", inside, err)
	}
	inside, err = IsInside(filepath.Join(link, "not yet"), f.repo)
	if err != nil || inside {
		t.Fatalf("isInside(link/not yet, repo) = %v, %v", inside, err)
	}

	cfg := mustConfig(t, nil)
	_, err = PrepareWorktree(PrepareOptions{
		Repo: f.repo, RunID: "run1", Policy: cfg.Policy, Isolation: cfg.Isolation, RecordedPath: link,
	})
	var wsErr *WorkspaceError
	if !errors.As(err, &wsErr) || !strings.Contains(wsErr.Message, "contains the repository itself") {
		t.Fatalf("prepareWorktree over a link to the repository: %v", err)
	}
}

// Go-only: a component Windows rejects (`a?b`) is ENOENT to libuv, so the
// containment check walks up past it instead of failing (ADR 0209).
func TestIsInsideWalksUpPastANameWindowsRejects(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("`?` is a valid file name character outside Windows")
	}
	f := newWorktreeFixture(t)
	inside, err := IsInside(f.repo, filepath.Join(f.base, "a?b", "run1"))
	if err != nil || inside {
		t.Fatalf("isInside = %v, %v", inside, err)
	}
	inside, err = IsInside(f.repo, filepath.Join(f.repo, "a?b", "run1"))
	if err != nil || !inside {
		t.Fatalf("isInside under the repository = %v, %v", inside, err)
	}
}

// Go-only: the PrepareWorktree paths the ported cases do not reach.
func TestPrepareWorktreeGitPaths(t *testing.T) {
	t.Parallel()
	t.Run("names the checkout that holds the run branch", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		cfg := mustConfig(t, nil)
		gitIn(t, f.repo, "checkout", "-q", "-b", "kalfa/run1")
		path := WorktreePathFor(f.repo, cfg.Isolation, "run1")

		_, err := PrepareWorktree(PrepareOptions{Repo: f.repo, RunID: "run1", Policy: cfg.Policy, Isolation: cfg.Isolation})
		var wsErr *WorkspaceError
		if !errors.As(err, &wsErr) {
			t.Fatalf("err = %v (%T), want a WorkspaceError", err, err)
		}
		prefix := "could not create the run worktree at " + path + ":\n  git "
		suffix := "\n  kalfa/run1 is checked out somewhere else — probably your own checkout. " +
			"Switch that checkout to another branch, then resume."
		if !strings.HasPrefix(wsErr.Message, prefix) || !strings.HasSuffix(wsErr.Message, suffix) {
			t.Fatalf("message = %q", wsErr.Message)
		}
	})

	t.Run("recreates a deleted worktree from the branch", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		first := f.prepare(t, "run1", "")
		writeFile(t, filepath.Join(first.WorkDir, "work.txt"), "x\n")
		gitIn(t, first.WorkDir, "add", ".")
		gitIn(t, first.WorkDir, "commit", "-q", "-m", "T1: work")
		tip := gitIn(t, f.repo, "rev-parse", "kalfa/run1")
		if err := os.RemoveAll(first.WorkDir); err != nil {
			t.Fatal(err)
		}

		second := f.prepare(t, "run1", first.WorkDir)
		if second.Action != "recreated" || second.WorkDir != first.WorkDir {
			t.Fatalf("workspace = %+v", second)
		}
		if head := gitIn(t, second.WorkDir, "rev-parse", "HEAD"); head != tip {
			t.Fatalf("HEAD = %s, want %s", head, tip)
		}
	})
}

// Go-only: DetectSetup and SetupWarning, whose TypeScript cases are the
// doctor's (G4).
func TestSetupDetection(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if got := DetectSetup(dir); got == nil || len(got) != 0 {
		t.Fatalf("detectSetup(empty) = %#v", got)
	}
	if got := SetupWarning(nil, dir); got != "" {
		t.Fatalf("setupWarning(no lockfile) = %q", got)
	}
	writeFile(t, filepath.Join(dir, "yarn.lock"), "")
	writeFile(t, filepath.Join(dir, "bun.lock"), "")
	if got := DetectSetup(dir); !reflect.DeepEqual(got, []string{"yarn install --frozen-lockfile"}) {
		t.Fatalf("detectSetup = %q", got)
	}
	want := "warning: isolation.setup is empty, but this project has a lockfile. The worktree is a\n" +
		"bare checkout with no installed dependencies, so gates that need them will fail on\n" +
		"every attempt. Add to kalfa.yaml:\n" +
		"  isolation:\n" +
		"    setup: [\"yarn install --frozen-lockfile\"]\n\n"
	if got := SetupWarning([]string{}, dir); got != want {
		t.Fatalf("setupWarning = %q", got)
	}
	if got := SetupWarning([]string{"make deps"}, dir); got != "" {
		t.Fatalf("setupWarning(with setup) = %q", got)
	}
}

// Go-only: RunBranch follows String.prototype.replace with a string pattern.
func TestRunBranch(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ branch, runID, want string }{
		{"kalfa/{run_id}", "run1", "kalfa/run1"},
		{"kalfa/{run_id}/{run_id}", "r", "kalfa/r/{run_id}"},
		{"fixed", "r", "fixed"},
		{"k/{run_id}", "a$$b$&c", "k/a$b{run_id}c"},
	} {
		cfg := mustConfig(t, map[string]any{"policy": map[string]any{"review": false, "branch": c.branch}})
		if got := RunBranch(cfg.Policy, c.runID); got != c.want {
			t.Errorf("runBranch(%q, %q) = %q, want %q", c.branch, c.runID, got, c.want)
		}
	}
}

// tests/git-status.test.ts: its beforeEach.
func newStatusRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	initRepo(t, dir)
	// Git's default, set so a user's global `core.quotePath false` cannot
	// hide the octal-escaped C strings.
	gitIn(t, dir, "config", "core.quotePath", "true")
	writeFile(t, filepath.Join(dir, "docs", "SPEC.md"), "# spec\n")
	writeFile(t, filepath.Join(dir, "src.txt"), "original\n")
	writeFile(t, filepath.Join(dir, "zz.txt"), "original\n")
	writeFile(t, filepath.Join(dir, "türkçe dosya.txt"), "original\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func mustChanges(t *testing.T, dir string) []git.StatusEntry {
	t.Helper()
	entries, err := UncommittedChanges(dir)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// tests/git-status.test.ts, describe('uncommittedWarning').
func TestUncommittedWarning(t *testing.T) {
	t.Parallel()
	t.Run("names docs/SPEC.md when it is modified and unstaged", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		writeFile(t, filepath.Join(dir, "docs", "SPEC.md"), "# spec, edited\n")

		warning := UncommittedWarning(mustChanges(t, dir))

		if !strings.Contains(warning, "The agents will not see docs/SPEC.md.") {
			t.Fatalf("warning = %q", warning)
		}
		if !strings.Contains(warning, "   M docs/SPEC.md\n") {
			t.Fatalf("warning = %q", warning)
		}
	})

	t.Run("leaves out a tracked .kalfa file modified and unstaged, even when it sorts first", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		writeFile(t, filepath.Join(dir, ".kalfa", "old.json"), "{}\n")
		gitIn(t, dir, "add", "-f", ".kalfa/old.json")
		gitIn(t, dir, "commit", "-q", "-m", "state committed before the ignore file existed")
		writeFile(t, filepath.Join(dir, ".kalfa", "old.json"), "{\"changed\":true}\n")
		writeFile(t, filepath.Join(dir, "zz.txt"), "changed\n")

		if got, want := mustChanges(t, dir), []git.StatusEntry{{Code: " M", Path: "zz.txt"}}; !reflect.DeepEqual(got, want) {
			t.Fatalf("uncommittedChanges = %#v", got)
		}
	})

	t.Run("keeps a staged rename of docs/SPEC.md into .kalfa/, since it removes a project file", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		if err := os.MkdirAll(filepath.Join(dir, ".kalfa"), 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "mv", "docs/SPEC.md", ".kalfa/SPEC.md")

		want := []git.StatusEntry{{Code: "R ", Path: ".kalfa/SPEC.md", OrigPath: "docs/SPEC.md"}}
		if got := mustChanges(t, dir); !reflect.DeepEqual(got, want) {
			t.Fatalf("uncommittedChanges = %#v", got)
		}
		if warning := UncommittedWarning(mustChanges(t, dir)); !strings.Contains(warning, "docs/SPEC.md -> .kalfa/SPEC.md") {
			t.Fatalf("warning = %q", warning)
		}
	})

	// Review finding 20261203-134720:F1.7:1: git separates path components
	// with `/` on every platform, so on POSIX `.kalfa\SPEC.md` is a
	// root-level project file. Read as `.kalfa/SPEC.md`, the rename looked
	// wholly internal.
	t.Run("keeps a staged rename into .kalfa/ from a root file whose name holds a backslash", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("it.skipIf(process.platform === 'win32')")
		}
		dir := newStatusRepo(t)
		if err := os.MkdirAll(filepath.Join(dir, ".kalfa"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, `.kalfa\SPEC.md`), "# spec\n")
		gitIn(t, dir, "--literal-pathspecs", "add", `.kalfa\SPEC.md`)
		gitIn(t, dir, "commit", "-q", "-m", "a root file named with a backslash")
		gitIn(t, dir, "--literal-pathspecs", "mv", `.kalfa\SPEC.md`, ".kalfa/SPEC.md")

		want := []git.StatusEntry{{Code: "R ", Path: ".kalfa/SPEC.md", OrigPath: `.kalfa\SPEC.md`}}
		if got := mustChanges(t, dir); !reflect.DeepEqual(got, want) {
			t.Fatalf("uncommittedChanges = %#v", got)
		}
	})

	t.Run("still leaves out a staged rename that stays inside .kalfa/", func(t *testing.T) {
		t.Parallel()
		dir := newStatusRepo(t)
		writeFile(t, filepath.Join(dir, ".kalfa", "old.json"), "{}\n")
		gitIn(t, dir, "add", "-f", ".kalfa/old.json")
		gitIn(t, dir, "commit", "-q", "-m", "state committed before the ignore file existed")
		gitIn(t, dir, "mv", ".kalfa/old.json", ".kalfa/new.json")

		if got := mustChanges(t, dir); len(got) != 0 {
			t.Fatalf("uncommittedChanges = %#v", got)
		}
	})
}
