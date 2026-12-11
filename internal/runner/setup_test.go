package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// tests/worktree.test.ts, describe('worktree: setup').

// cwdBuilder is builderWriting of tests/worktree.test.ts: a builder that
// writes into whatever directory it is handed, and counts its calls.
type cwdBuilder struct {
	t    *testing.T
	dir  func() string
	mu   sync.Mutex
	n    int
	each func(cwd string)
}

func (b *cwdBuilder) Provider() string { return "claude" }
func (b *cwdBuilder) Label() string    { return "stub" }

func (b *cwdBuilder) calls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.n
}

func (b *cwdBuilder) Invoke(_ context.Context, _ string, opts agents.InvokeOptions) (types.AgentRun, error) {
	b.mu.Lock()
	b.n++
	n := b.n
	b.mu.Unlock()
	if b.each != nil {
		b.each(opts.Cwd)
	} else {
		// The runner must point the agent at the work dir, not the checkout.
		if b.dir != nil && opts.Cwd != b.dir() {
			b.t.Errorf("builder cwd = %q, want %q", opts.Cwd, b.dir())
		}
		writeFile(b.t, filepath.Join(opts.Cwd, "work-"+strconv.Itoa(n)+".txt"), "attempt "+strconv.Itoa(n)+"\n")
	}
	return types.AgentRun{Text: "done", Ok: true, CostUsd: 0.01, CostKnown: boolPtr(true), DurationMs: 5}, nil
}

type setupRunResult struct {
	ws      Workspace
	runner  *Runner
	store   *state.StateStore
	journal *journal.Journal
}

// setupRun is setupRun of tests/worktree.test.ts, for run id run1 and the
// one task T1.
func (f worktreeFixture) setupRun(t *testing.T, setup []string, builder agents.Invoker, recordedPath string) setupRunResult {
	t.Helper()
	const runID = "run1"
	cfg := mustConfig(t, nil)
	ws := f.prepare(t, runID, recordedPath)
	p, issues := plan.ParsePlan(map[string]any{"version": 1, "goal": "test", "tasks": []any{task("T1", "first")}})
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
	if builder == nil {
		builder = &cwdBuilder{t: t, dir: func() string { return ws.WorkDir }}
	}
	r := New(Options{
		Cwd:         f.repo,
		WorkDir:     ws.WorkDir,
		Setup:       setup,
		Config:      cfg,
		Plan:        p,
		PlanPath:    "plan.json",
		RunID:       runID,
		Store:       store,
		Journal:     j,
		Artifacts:   artifacts,
		MakeInvoker: func(string) agents.Invoker { return builder },
	})
	return setupRunResult{ws: ws, runner: r, store: store, journal: j}
}

const installs = `node -e "require('fs').mkdirSync('node_modules',{recursive:true});` +
	`require('fs').writeFileSync('node_modules/marker','ok')"`

const leavesJunk = `node -e "require('fs').writeFileSync('build.out','x')"`

// setupErr is the run's error as a *SetupError, failing the test otherwise.
func setupErr(t *testing.T, err error) *SetupError {
	t.Helper()
	var setup *SetupError
	if !errors.As(err, &setup) {
		t.Fatalf("err = %v (%T), want a SetupError", err, err)
	}
	return setup
}

func TestWorktreeSetup(t *testing.T) {
	t.Parallel()
	t.Run("runs setup in the worktree before the first task, and records it", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		sawInstall := false
		builder := &cwdBuilder{t: t, each: func(cwd string) {
			_, err := os.Stat(filepath.Join(cwd, "node_modules", "marker"))
			sawInstall = err == nil
			writeFile(t, filepath.Join(cwd, "a.txt"), "x\n")
		}}
		s := f.setupRun(t, []string{installs}, builder, "")
		summary, err := s.runner.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if summary.Counts[state.TaskDone] != 1 {
			t.Fatalf("counts = %v", summary.Counts)
		}

		if !sawInstall {
			t.Fatal("the builder did not see the install")
		}
		if _, err := os.Stat(filepath.Join(s.ws.WorkDir, "node_modules", "marker")); err != nil {
			t.Fatalf("worktree marker: %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.repo, "node_modules")); !os.IsNotExist(err) {
			t.Fatalf("the checkout has node_modules: %v", err)
		}
		if at := s.store.Run().SetupCompletedAt; at == nil || *at == "" {
			t.Fatal("setupCompletedAt is not set")
		}
		if _, err := os.Stat(filepath.Join(f.repo, ".kalfa", "runs", "run1", "setup", "setup-1.stdout.log")); err != nil {
			t.Fatalf("setup log: %v", err)
		}
	})

	t.Run("a failing setup aborts before any agent is spent, with the output kept", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		var ws Workspace
		builder := &cwdBuilder{t: t, dir: func() string { return ws.WorkDir }}
		s := f.setupRun(t, []string{`node -e "console.log('resolving deps'); process.exit(3)"`}, builder, "")
		ws = s.ws

		_, err := s.runner.Run(context.Background())
		setupErr(t, err)

		if n := builder.calls(); n != 0 {
			t.Fatalf("builder calls = %d", n)
		}
		if at := s.store.Run().SetupCompletedAt; at != nil {
			t.Fatalf("setupCompletedAt = %q", *at)
		}
		out := readText(t, filepath.Join(f.repo, ".kalfa", "runs", "run1", "setup", "setup-1.stdout.log"))
		if !strings.Contains(out, "resolving deps") {
			t.Fatalf("setup log = %q", out)
		}
		failed := false
		for _, e := range s.journal.Read() {
			if e["type"] == "setup_failed" {
				failed = true
			}
		}
		if !failed {
			t.Fatal("no setup_failed in the journal")
		}
		// Nothing was committed on the run branch.
		if gitIn(t, f.repo, "rev-parse", "kalfa/run1") != gitIn(t, f.repo, "rev-parse", f.userBranch) {
			t.Fatal("the run branch moved")
		}
	})

	t.Run("refuses a setup that leaves files git would commit", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		s := f.setupRun(t, []string{leavesJunk}, nil, "")

		_, err := s.runner.Run(context.Background())
		if e := setupErr(t, err); !strings.Contains(e.Message, "git does not ignore") {
			t.Fatalf("message = %q", e.Message)
		}
		if gitIn(t, f.repo, "rev-parse", "kalfa/run1") != gitIn(t, f.repo, "rev-parse", f.userBranch) {
			t.Fatal("the run branch moved")
		}
	})

	// The resume the failure message suggests reuses the same worktree, and
	// the junk the failed setup left is still in it. Comparing against "what
	// was there before setup" would wave it through into the first commit.
	t.Run("still refuses on resume, when the junk is already there before setup runs", func(t *testing.T) {
		t.Parallel()
		f := newWorktreeFixture(t)
		first := f.setupRun(t, []string{leavesJunk}, nil, "")
		_, err := first.runner.Run(context.Background())
		if e := setupErr(t, err); !strings.Contains(e.Message, "git does not ignore") {
			t.Fatalf("message = %q", e.Message)
		}

		second := f.setupRun(t, []string{`node -e "0"`}, nil, first.ws.WorkDir)
		if second.ws.Action != "reused" {
			t.Fatalf("action = %q", second.ws.Action)
		}
		_, err = second.runner.Run(context.Background())
		if e := setupErr(t, err); !regexp.MustCompile(`build\.out[\s\S]*kalfa run --new`).MatchString(e.Message) {
			t.Fatalf("message = %q", e.Message)
		}
		if gitIn(t, f.repo, "rev-parse", "kalfa/run1") != gitIn(t, f.repo, "rev-parse", f.userBranch) {
			t.Fatal("the run branch moved")
		}
	})
}
