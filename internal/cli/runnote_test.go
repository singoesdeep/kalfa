package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
)

// noteTask is one id and status of previousRun, in order.
type noteTask struct {
	id     string
	status state.TaskStatus
}

// previousRun is the TypeScript test's previous(tasks).
func previousRun(tasks ...noteTask) *state.RunRecord {
	record := &state.RunRecord{SchemaVersion: 2, RunID: "prev-run", StartedAt: "2026-12-01T10:00:00Z", PlanPath: "kalfa.plan.json"}
	for _, task := range tasks {
		record.Tasks.Set(task.id, &state.TaskRecord{ID: task.id, Status: task.status, Attempts: []state.AttemptRecord{}})
	}
	return record
}

// notePlan is the TypeScript test's plan(ids).
func notePlan(ids ...string) plan.Plan {
	p := plan.Plan{Version: 1, Goal: "g"}
	for _, id := range ids {
		p.Tasks = append(p.Tasks, plan.Task{ID: id, Title: id, Deps: []string{}, Files: []string{}})
	}
	return p
}

// The 'fresh run note' describe of tests/run-note.test.ts.
func TestFreshRunNote(t *testing.T) {
	done, blocked := state.TaskDone, state.TaskBlocked

	t.Run(`says "will redo" only for done tasks whose ids are in the current plan`, func(t *testing.T) {
		note := freshRunNote(previousRun(noteTask{"T1", done}, noteTask{"T2", done}, noteTask{"T3", done}, noteTask{"T4", blocked}),
			notePlan("T1", "T2", "X9"), nil)
		mustContain(t, note, "already completed 2 task(s) that are also in this plan (T1, T2)")
		mustContain(t, note, "will redo them")
		mustNotContain(t, note, "T3")
		// The whole text, as src/cli/run-note.ts writes it.
		want := "note: run prev-run already completed 2 task(s) that are also in this plan (T1, T2). This is a fresh run and will redo them.\n\n"
		if note != want {
			t.Errorf("note = %q, want %q", note, want)
		}
	})

	t.Run("full overlap counts every done task", func(t *testing.T) {
		note := freshRunNote(previousRun(noteTask{"T1", done}, noteTask{"T2", done}), notePlan("T1", "T2"), nil)
		mustContain(t, note, "already completed 2 task(s)")
		mustContain(t, note, "will redo them")
	})

	t.Run("a new plan with no overlapping ids says so and names the previous run", func(t *testing.T) {
		note := freshRunNote(previousRun(noteTask{"T1", done}, noteTask{"T2", done}), notePlan("K1", "K2"), nil)
		mustContain(t, note, "new plan with no tasks overlapping the previous run prev-run")
		mustNotContain(t, note, "will redo")
	})

	t.Run("shared ids that were never completed are not redone", func(t *testing.T) {
		note := freshRunNote(previousRun(noteTask{"T1", blocked}), notePlan("T1"), nil)
		mustNotContain(t, note, "will redo")
		mustContain(t, note, "nothing will be redone")
		want := "note: run prev-run shares task ids with this plan but completed none of them. This is a fresh run; nothing will be redone.\n\n"
		if note != want {
			t.Errorf("note = %q, want %q", note, want)
		}
	})

	t.Run("a plan whose parentRunId is the previous run is called a follow-up of it", func(t *testing.T) {
		parent := "prev-run"
		note := freshRunNote(previousRun(noteTask{"T1", done}), notePlan("F1", "F2"), &parent)
		mustContain(t, note, "follow-up of run prev-run")
		mustNotContain(t, note, "will redo")
		mustNotContain(t, note, "new plan")
	})

	t.Run("a parentRunId naming some other run is not a follow-up of this one", func(t *testing.T) {
		parent := "older-run"
		note := freshRunNote(previousRun(noteTask{"T1", done}), notePlan("F1"), &parent)
		mustNotContain(t, note, "follow-up")
		mustContain(t, note, "new plan")
		want := "note: this is a new plan with no tasks overlapping the previous run prev-run. This is a fresh run; nothing will be redone.\n\n"
		if note != want {
			t.Errorf("note = %q, want %q", note, want)
		}
	})

	t.Run("a follow-up that also redoes a done task says both", func(t *testing.T) {
		parent := "prev-run"
		note := freshRunNote(previousRun(noteTask{"T1", done}), notePlan("T1", "F2"), &parent)
		want := "note: this plan is a follow-up of run prev-run. This is a fresh run.\n" +
			"note: run prev-run already completed 1 task(s) that are also in this plan (T1). This is a fresh run and will redo them.\n\n"
		if note != want {
			t.Errorf("note = %q, want %q", note, want)
		}
	})
}

// The expected texts below are what src/cli/run-prose.ts writes for the
// same inputs.
func TestWriteRunStart(t *testing.T) {
	cwd := t.TempDir()
	j, err := journal.New(cwd, "r", "", state.NewRedactor(nil, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	options := func(runID string, parallel int, setup []string) runner.Options {
		cfg := config.Config{}
		cfg.Policy.Parallel = parallel
		cfg.Isolation.Setup = setup
		return runner.Options{Cwd: cwd, RunID: runID, Plan: plan.Plan{Version: 1, Goal: "ship it"}, Config: cfg, Journal: j}
	}
	cases := []struct {
		name      string
		run       runner.Options
		workspace runner.Workspace
		want      string
	}{
		{
			"in place",
			options("r1", 1, nil),
			runner.Workspace{Mode: "none", Repo: cwd, WorkDir: cwd, Action: "in-place"},
			"kalfa run r1\nship it\nevents in .kalfa/journal.jsonl · follow with: kalfa status --watch\n\n",
		},
		{
			"worktree with parallel lanes and setup",
			options("r2", 3, []string{"npm ci", "make"}),
			runner.Workspace{Mode: "worktree", Repo: cwd, WorkDir: "/wt/r2", Branch: "kalfa/r2", Action: "created"},
			"kalfa run r2\nship it\nworktree /wt/r2 (created) on kalfa/r2 — your checkout is not touched\n" +
				"parallel up to 3 tasks — each in a worktree under " + filepath.FromSlash("/wt/r2.tasks") + ", set up with npm ci && make\n" +
				"events in .kalfa/journal.jsonl · follow with: kalfa status --watch\n\n",
		},
		{
			"worktree with parallel lanes, no setup",
			options("r3", 2, []string{}),
			runner.Workspace{Mode: "worktree", Repo: cwd, WorkDir: "/wt/r3", Branch: "kalfa/r3", Action: "reused"},
			"kalfa run r3\nship it\nworktree /wt/r3 (reused) on kalfa/r3 — your checkout is not touched\n" +
				"parallel up to 2 tasks — each in a worktree under " + filepath.FromSlash("/wt/r3.tasks") + "\n" +
				"events in .kalfa/journal.jsonl · follow with: kalfa status --watch\n\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out strings.Builder
			writeRunStart(func(text string) { out.WriteString(text) }, c.run, c.workspace)
			if got := out.String(); got != c.want {
				t.Errorf("writeRunStart =\n%q\nwant\n%q", got, c.want)
			}
		})
	}
}

func TestWriteRunTotals(t *testing.T) {
	startedAt := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	now := startedAt.Add(12345 * time.Millisecond)
	yes := true
	cases := []struct {
		name    string
		summary runner.RunSummary
		record  *state.RunRecord
		want    string
	}{
		{
			"exact cost",
			runner.RunSummary{Counts: map[state.TaskStatus]int{state.TaskDone: 2, state.TaskBlocked: 1}, CostUsd: 0.12345},
			&state.RunRecord{},
			"\n2 done, 1 blocked, 0 skipped  ·  $0.1235  ·  12.3s\n",
		},
		{
			"interrupted tasks and a marked cost",
			runner.RunSummary{Counts: map[state.TaskStatus]int{state.TaskRunning: 2, state.TaskSkipped: 3}, CostUsd: 1.5},
			&state.RunRecord{CostEstimated: &yes, CostIncomplete: &yes},
			"\n0 done, 0 blocked, 3 skipped, 2 interrupted (a resume restarts them)  ·  ~$1.5000+  ·  12.3s\n" +
				"part of this cost is ESTIMATED (~) from token counts and a price table — override `pricing` in kalfa.yaml if your rates differ; " +
				"part of this cost is UNKNOWN (+): an agent reported neither cost nor usable token counts, so the total is a floor and max_run_cost_usd was enforced against that floor\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out strings.Builder
			writeRunTotals(func(text string) { out.WriteString(text) }, c.summary, c.record, startedAt, now)
			if got := out.String(); got != c.want {
				t.Errorf("writeRunTotals =\n%q\nwant\n%q", got, c.want)
			}
		})
	}
}
