package runner

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// The cases of tests/worktree.test.ts that run a Runner with a workDir. The
// ones that only prepare a worktree are in workspace_test.go, and
// describe('worktree: setup') is in setup_test.go. The doctor cases of
// describe('worktree: config and doctor') are G4 (internal/doctor).

// worktreeRunOptions is the opts of setupRun in tests/worktree.test.ts.
type worktreeRunOptions struct {
	configOver   map[string]any
	tasks        []any
	builder      agents.Invoker
	recordedPath string
}

// run is setupRun of tests/worktree.test.ts for run id run1, with the
// plan's tasks and config overrides of the case.
func (f worktreeFixture) run(t *testing.T, o worktreeRunOptions) setupRunResult {
	t.Helper()
	const runID = "run1"
	cfg := mustConfig(t, o.configOver)
	ws, err := PrepareWorktree(PrepareOptions{
		Repo: f.repo, RunID: runID, Policy: cfg.Policy, Isolation: cfg.Isolation, RecordedPath: o.recordedPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	tasks := o.tasks
	if tasks == nil {
		tasks = []any{task("T1", "first")}
	}
	p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": tasks})
	if len(issues) > 0 {
		t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
	}
	store, err := state.NewStateStore(f.repo, runID, "plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(f.repo, runID, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	artifacts, err := state.NewArtifactStore(f.repo, runID, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	builder := o.builder
	if builder == nil {
		builder = &cwdBuilder{t: t, dir: func() string { return ws.WorkDir }}
	}
	r := New(Options{
		Cwd: f.repo, WorkDir: ws.WorkDir, Config: cfg, Plan: p, PlanPath: "plan.json", RunID: runID,
		Store: store, Journal: j, Artifacts: artifacts,
		MakeInvoker: func(string) agents.Invoker { return builder },
	})
	return setupRunResult{ws: ws, runner: r, store: store, journal: j}
}

func (s setupRunResult) mustRun(t *testing.T) RunSummary {
	t.Helper()
	summary, err := s.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return summary
}

func mustReadRunRecord(t *testing.T, repo string) *state.RunRecord {
	t.Helper()
	run, err := state.ReadRunRecord(repo, "")
	if err != nil || run == nil {
		t.Fatalf("readRunRecord = %v, %v", run, err)
	}
	return run
}

func expectFile(t *testing.T, path string, present bool) {
	t.Helper()
	if exists(path) != present {
		t.Fatalf("%s exists = %v, want %v", path, !present, present)
	}
}

func expectText(t *testing.T, path, want string) {
	t.Helper()
	if got := readText(t, path); got != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

func strPtrIs(p *string, want string) bool { return p != nil && *p == want }

// tests/worktree.test.ts, describe('worktree: where the run happens').
func TestWorktreeRunWhereTheRunHappens(t *testing.T) {
	t.Parallel()
	t.Run("never switches or edits the user's checkout, and commits land on the run branch", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		s := f.run(t, worktreeRunOptions{tasks: []any{task("T1", "first"), task("T2", "second")}})
		userHead := gitIn(t, f.repo, "rev-parse", "HEAD")

		summary := s.mustRun(t)

		if summary.Counts[state.TaskDone] != 2 {
			t.Fatalf("counts = %v", summary.Counts)
		}
		// The user's checkout: same branch, same commit, nothing new on disk.
		if b := gitIn(t, f.repo, "rev-parse", "--abbrev-ref", "HEAD"); b != f.userBranch {
			t.Fatalf("user branch = %q, want %q", b, f.userBranch)
		}
		if h := gitIn(t, f.repo, "rev-parse", "HEAD"); h != userHead {
			t.Fatalf("user HEAD = %q, want %q", h, userHead)
		}
		if st := gitIn(t, f.repo, "status", "--porcelain"); st != "" {
			t.Fatalf("user status = %q", st)
		}
		expectFile(t, filepath.Join(f.repo, "work-1.txt"), false)
		expectFile(t, filepath.Join(f.repo, "TASKS.md"), false)
		// The run branch: both tasks, plus Kalfa's bookkeeping, on top of the
		// seed.
		subjects := lines(gitIn(t, f.repo, "log", "--format=%s", f.userBranch+"..kalfa/run1"))
		for _, prefix := range []string{"T1:", "T2:"} {
			found := false
			for _, s := range subjects {
				found = found || strings.HasPrefix(s, prefix)
			}
			if !found {
				t.Fatalf("no %s commit in %q", prefix, subjects)
			}
		}
		expectFile(t, filepath.Join(s.ws.WorkDir, "TASKS.md"), true)
		if st := gitIn(t, s.ws.WorkDir, "status", "--porcelain"); st != "" {
			t.Fatalf("worktree status = %q", st)
		}
	})

	t.Run("keeps state in the main checkout and never gives the worktree a .kalfa", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		s := f.run(t, worktreeRunOptions{})
		s.mustRun(t)

		run := mustReadRunRecord(t, f.repo)
		if !strPtrIs(run.Isolation, "worktree") || !strPtrIs(run.Worktree, s.ws.WorkDir) ||
			!strPtrIs(run.Branch, "kalfa/run1") || !strPtrIs(run.BaseBranch, f.userBranch) {
			t.Fatalf("run record = %s", jsonLine(t, run))
		}
		expectFile(t, filepath.Join(f.repo, ".kalfa", "journal.jsonl"), true)
		expectFile(t, filepath.Join(f.repo, ".kalfa", "runs", "run1"), true)
		expectFile(t, filepath.Join(s.ws.WorkDir, ".kalfa"), false)
		if files := gitIn(t, s.ws.WorkDir, "ls-files"); strings.Contains(files, ".kalfa") {
			t.Fatalf("ls-files = %q", files)
		}
	})

	t.Run("leaves uncommitted user changes out of the run, and in place", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		writeFile(t, filepath.Join(f.repo, "seed.txt"), "my edit in progress\n")
		writeFile(t, filepath.Join(f.repo, "scratch.txt"), "mine\n")

		s := f.run(t, worktreeRunOptions{})
		s.mustRun(t)

		expectText(t, filepath.Join(s.ws.WorkDir, "seed.txt"), "seed\n")
		expectFile(t, filepath.Join(s.ws.WorkDir, "scratch.txt"), false)
		if names := gitIn(t, s.ws.WorkDir, "show", "--name-only", "--format=", "kalfa/run1"); strings.Contains(names, "scratch.txt") {
			t.Fatalf("run branch tip touches scratch.txt: %q", names)
		}
		// ...and the user's own work is exactly where they left it.
		expectText(t, filepath.Join(f.repo, "seed.txt"), "my edit in progress\n")
		expectText(t, filepath.Join(f.repo, "scratch.txt"), "mine\n")
	})

	t.Run("writes BLOCKED.md and parks failed work in the worktree, not the checkout", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		s := f.run(t, worktreeRunOptions{configOver: map[string]any{
			"gates":  []any{gate("fails", "exit 1")},
			"policy": map[string]any{"review": false, "max_attempts": 1},
		}})
		s.mustRun(t)

		t1 := s.store.Task("T1")
		if t1.Status != state.TaskBlocked {
			t.Fatalf("T1 status = %q", t1.Status)
		}
		expectFile(t, filepath.Join(s.ws.WorkDir, "BLOCKED.md"), true)
		expectFile(t, filepath.Join(f.repo, "BLOCKED.md"), false)
		blocked := readText(t, filepath.Join(s.ws.WorkDir, "BLOCKED.md"))
		// Recovery by sha: the stash stack is shared with the user's checkout.
		if t1.StashRef == nil || !strings.Contains(blocked, "git stash apply "+*t1.StashRef) {
			t.Fatalf("BLOCKED.md does not name the stash %v:\n%s", t1.StashRef, blocked)
		}
		if !strings.Contains(blocked, "paths are under "+f.repo) {
			t.Fatalf("BLOCKED.md does not say where paths are:\n%s", blocked)
		}
		if st := gitIn(t, f.repo, "status", "--porcelain"); st != "" {
			t.Fatalf("user status = %q", st)
		}
	})
}

// tests/worktree.test.ts, describe('worktree: resume').
func TestWorktreeRunResume(t *testing.T) {
	t.Parallel()
	t.Run("reuses the existing worktree", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		first := f.run(t, worktreeRunOptions{})
		first.mustRun(t)

		again := f.prepare(t, "run1", first.ws.WorkDir)
		if again.Action != "reused" {
			t.Fatalf("action = %q", again.Action)
		}
		if again.WorkDir != first.ws.WorkDir {
			t.Fatalf("workDir = %q, want %q", again.WorkDir, first.ws.WorkDir)
		}
	})

	t.Run("recreates a deleted worktree from the branch, with the earlier commits", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		tasks := []any{task("T1", "first"), task("T2", "second")}
		first := f.run(t, worktreeRunOptions{tasks: tasks})
		first.mustRun(t)
		tip := gitIn(t, f.repo, "rev-parse", "kalfa/run1")
		if err := os.RemoveAll(first.ws.WorkDir); err != nil {
			t.Fatal(err)
		}

		builder := &cwdBuilder{t: t, dir: func() string { return first.ws.WorkDir }}
		second := f.run(t, worktreeRunOptions{tasks: tasks, recordedPath: first.ws.WorkDir, builder: builder})

		if second.ws.Action != "recreated" {
			t.Fatalf("action = %q", second.ws.Action)
		}
		if head := gitIn(t, second.ws.WorkDir, "rev-parse", "HEAD"); head != tip {
			t.Fatalf("worktree HEAD = %q, want %q", head, tip)
		}
		second.mustRun(t)
		// Both tasks were done before; nothing is redone.
		if n := builder.calls(); n != 0 {
			t.Fatalf("builder calls = %d, want 0", n)
		}
		// And the base stays where the run started, not at the resumed tip.
		if want := gitIn(t, f.repo, "rev-parse", f.userBranch); !strPtrIs(second.store.Run().BaseCommit, want) {
			t.Fatalf("baseCommit = %v, want %q", second.store.Run().BaseCommit, want)
		}
	})
}

// tests/worktree.test.ts, describe('worktree: after the run').
func TestWorktreeRunAfterTheRun(t *testing.T) {
	t.Parallel()
	t.Run("removes the worktree on request and keeps the branch", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		s := f.run(t, worktreeRunOptions{})
		s.mustRun(t)

		if got := RemoveRunWorktree(f.repo, s.ws.WorkDir); got != "" {
			t.Fatalf("removeRunWorktree = %q", got)
		}
		expectFile(t, s.ws.WorkDir, false)
		if log := gitIn(t, f.repo, "log", "--format=%s", "kalfa/run1"); !strings.Contains(log, "T1:") {
			t.Fatalf("run branch log = %q", log)
		}
	})

	t.Run("will not remove a worktree with uncommitted work in it", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		s := f.run(t, worktreeRunOptions{})
		s.mustRun(t)
		writeFile(t, filepath.Join(s.ws.WorkDir, "unsaved.txt"), "x")

		if got := RemoveRunWorktree(f.repo, s.ws.WorkDir); !regexp.MustCompile(`kept the worktree`).MatchString(got) {
			t.Fatalf("removeRunWorktree = %q", got)
		}
		expectFile(t, filepath.Join(s.ws.WorkDir, "unsaved.txt"), true)
	})

	t.Run("tells the user where the result is and how to read it", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		s := f.run(t, worktreeRunOptions{})
		s.mustRun(t)

		hints := strings.Join(ReviewHints(mustReadRunRecord(t, f.repo), ReviewHintsOptions{}), "\n")
		for _, want := range []string{
			s.ws.WorkDir,
			"git log --oneline " + f.userBranch + "..kalfa/run1",
			"git diff " + f.userBranch + "...kalfa/run1",
			`cd "` + s.ws.WorkDir + `"`,
		} {
			if !strings.Contains(hints, want) {
				t.Fatalf("hints do not contain %q:\n%s", want, hints)
			}
		}
	})
}
