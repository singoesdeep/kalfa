package board

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Ported from tests/board.test.ts. Its describe('spec validation') and
// describe('specPrompt') test src/spec, not the board; they are ported in
// internal/planning/spec_test.go.

func ptr[T any](v T) *T { return &v }

func mustPlan(t *testing.T, raw map[string]any) plan.Plan {
	t.Helper()
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		t.Fatalf("ParsePlan: %v", issues)
	}
	return p
}

func taskSpec(id, title string, deps ...string) map[string]any {
	m := map[string]any{"id": id, "title": title}
	if len(deps) > 0 {
		d := make([]any, len(deps))
		for i, x := range deps {
			d[i] = x
		}
		m["deps"] = d
	}
	return m
}

func basePlan(t *testing.T) plan.Plan {
	return mustPlan(t, map[string]any{
		"version": float64(1),
		"goal":    "Add rate limiting",
		"tasks": []any{
			taskSpec("T1", "Limiter"),
			taskSpec("T2", "Wire it up", "T1"),
			taskSpec("T3", "Docs", "T2"),
		},
	})
}

// baseRun builds the file's `run` afresh each time: a RunRecord's Tasks
// shares its map when copied, so the TypeScript `{...run}` pattern is a new
// record here.
func baseRun() *state.RunRecord {
	run := &state.RunRecord{
		SchemaVersion: 1,
		RunID:         "20260816-031500",
		StartedAt:     "2026-08-16T03:15:00.000Z",
		PlanPath:      "kalfa.plan.json",
		Branch:        ptr("kalfa/20260816-031500"),
	}
	run.Tasks.Set("T1", &state.TaskRecord{ID: "T1", Status: state.TaskDone, Attempts: []state.AttemptRecord{}, Commit: ptr("abcdef1234"), CostUsd: 0.42, DurationMs: 1})
	run.Tasks.Set("T2", &state.TaskRecord{
		ID:     "T2",
		Status: state.TaskBlocked,
		Attempts: []state.AttemptRecord{{
			Attempt:          1,
			AgentCostUsd:     0.3,
			ReviewCostUsd:    0,
			DurationMs:       1,
			Gates:            []state.GateRecord{{GateResult: types.GateResult{Name: "test", Ok: false, ExitCode: 1, Output: "x", DurationMs: 1}}},
			ReviewFindings:   0,
			BlockingFindings: 0,
			Outcome:          state.OutcomeGateFailed,
		}},
		Reason:     ptr("no attempt passed verification in 3 attempts"),
		StashRef:   ptr("deadbeef99"),
		CostUsd:    0.3,
		DurationMs: 1,
	})
	return run
}

func contains(t *testing.T, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Errorf("expected to contain %q in:\n%s", sub, s)
	}
}

func notContains(t *testing.T, s, sub string) {
	t.Helper()
	if strings.Contains(s, sub) {
		t.Errorf("expected not to contain %q in:\n%s", sub, s)
	}
}

func matches(t *testing.T, s, pattern string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(s) {
		t.Errorf("expected to match /%s/ in:\n%s", pattern, s)
	}
}

func notMatches(t *testing.T, s, pattern string) {
	t.Helper()
	if regexp.MustCompile(pattern).MatchString(s) {
		t.Errorf("expected not to match /%s/ in:\n%s", pattern, s)
	}
}

func TestRenderBoard(t *testing.T) {
	p := basePlan(t)

	t.Run("shows every planned task, including ones the run never reached", func(t *testing.T) {
		board := RenderBoard(p, baseRun())
		contains(t, board, "T1: Limiter")
		contains(t, board, "T2: Wire it up")
		// T3 has no state record at all and must still appear, as pending.
		contains(t, board, "T3: Docs")
		contains(t, board, "| pending |")
	})

	t.Run("summarises progress and total cost at a glance", func(t *testing.T) {
		board := RenderBoard(p, baseRun())
		contains(t, board, "1/3 done")
		contains(t, board, "1 blocked")
		contains(t, board, "$0.7200")
	})

	t.Run("tells you how to recover work parked by a blocked task", func(t *testing.T) {
		board := RenderBoard(p, baseRun())
		contains(t, board, "## Needs you")
		contains(t, board, "no attempt passed verification")
		contains(t, board, "git stash")
		contains(t, board, "gate `test` failed")
	})

	// A blocked task's records live inside the stash, so a reader who goes to
	// docs/adr/ finds nothing and concludes the worker never reasoned about it.
	// It usually did, at length — that is what a block is made of.
	t.Run("points at the reasoning a blocked task left behind", func(t *testing.T) {
		withAdrs := baseRun()
		t2, _ := withAdrs.Tasks.Get("T2")
		t2.AdrsWritten = ptr(2.0)
		board := RenderBoard(p, withAdrs)
		contains(t, board, "**Decisions recorded:** 2")
		contains(t, board, "inside the stash below")
	})

	t.Run("offers the resume command while anything is outstanding", func(t *testing.T) {
		contains(t, RenderBoard(p, baseRun()), "kalfa run --run-id 20260816-031500")
	})

	t.Run("does not offer a resume once everything is done", func(t *testing.T) {
		finished := baseRun()
		finished.FinishedAt = ptr("2026-08-16T05:00:00.000Z")
		finished.Tasks = state.Tasks{}
		for _, task := range p.Tasks {
			finished.Tasks.Set(task.ID, &state.TaskRecord{ID: task.ID, Status: state.TaskDone, Attempts: []state.AttemptRecord{}, CostUsd: 0, DurationMs: 0})
		}
		board := RenderBoard(p, finished)
		contains(t, board, "3/3 done")
		notContains(t, board, "--run-id")
		contains(t, board, "Nothing outstanding")
	})

	t.Run("warns that it is regenerated, so nobody edits it by hand", func(t *testing.T) {
		matches(t, RenderBoard(p, baseRun()), `edits here are lost`)
	})
}

func TestRenderBoardPlain(t *testing.T) {
	p := basePlan(t)

	t.Run("renders one aligned line per task with a status marker", func(t *testing.T) {
		lines := strings.Split(RenderBoardPlain(p, baseRun(), PlainOptions{}), "\n")
		if len(lines) != 3 {
			t.Fatalf("got %d lines, want 3: %q", len(lines), lines)
		}
		contains(t, lines[0], "[x]")
		contains(t, lines[1], "[!]")
		contains(t, lines[2], "[ ]")
		contains(t, lines[0], "abcdef12")
	})
}

// The codex CLI does not report per-run cost, so a run with a codex reviewer
// spends more than it reports. Presenting that total as if it were the bill
// would be a lie, and max_run_cost_usd is enforced against it.
func TestCostIsNeverPresentedAsCompleteWhenItIsNot(t *testing.T) {
	p := basePlan(t)
	incomplete := func() *state.RunRecord {
		run := baseRun()
		run.CostIncomplete = ptr(true)
		return run
	}

	t.Run("marks the total as a floor", func(t *testing.T) {
		contains(t, RenderBoard(p, incomplete()), "$0.7200+")
	})

	t.Run("says why, rather than leaving a bare plus sign", func(t *testing.T) {
		board := RenderBoard(p, incomplete())
		matches(t, board, `Costs are a FLOOR`)
		matches(t, board, `reported neither its`)
	})

	// codex reports tokens, not dollars: its share is priced from a table, and
	// a priced estimate is neither a bill nor a floor.
	t.Run("marks an estimated total with ~ and no plus", func(t *testing.T) {
		run := baseRun()
		run.CostEstimated = ptr(true)
		board := RenderBoard(p, run)
		contains(t, board, "~$0.7200")
		notContains(t, board, "$0.7200+")
		matches(t, board, `ESTIMATES`)
	})

	t.Run("marks a total that is both estimated and incomplete with both", func(t *testing.T) {
		run := baseRun()
		run.CostEstimated = ptr(true)
		run.CostIncomplete = ptr(true)
		contains(t, RenderBoard(p, run), "~$0.7200+")
	})

	t.Run("leaves a complete total unqualified", func(t *testing.T) {
		board := RenderBoard(p, baseRun())
		contains(t, board, "$0.7200")
		notContains(t, board, "$0.7200+")
		notMatches(t, board, `FLOOR`)
	})
}

// A live multi-task run completed two tasks and wrote no decision records at
// all. That is the correct outcome when the spec left nothing to assume — and
// indistinguishable, from the outside, from assumptions made silently. Kalfa
// cannot tell which; it can refuse to let the question go unasked.
func TestDecisionRecordsThatWereNeverWritten(t *testing.T) {
	p := basePlan(t)
	done := func(id string, adrsWritten *float64) *state.TaskRecord {
		return &state.TaskRecord{ID: id, Status: state.TaskDone, Attempts: []state.AttemptRecord{}, CostUsd: 0, DurationMs: 0, AdrsWritten: adrsWritten}
	}
	withTasks := func(tasks ...*state.TaskRecord) *state.RunRecord {
		run := baseRun()
		run.Tasks = state.Tasks{}
		for _, rec := range tasks {
			run.Tasks.Set(rec.ID, rec)
		}
		return run
	}

	t.Run("says so when a run completed tasks and recorded nothing", func(t *testing.T) {
		board := RenderBoard(p, withTasks(done("T1", ptr(0.0)), done("T2", ptr(0.0)), done("T3", ptr(0.0))))
		contains(t, board, "## No decisions were recorded")
		contains(t, board, "3 task(s) completed")
		matches(t, board, `right outcome if the spec left nothing open`)
	})

	t.Run("stays quiet when decisions were recorded", func(t *testing.T) {
		board := RenderBoard(p, withTasks(done("T1", ptr(2.0)), done("T2", ptr(0.0)), done("T3", ptr(0.0))))
		notContains(t, board, "No decisions were recorded")
	})

	t.Run("stays quiet when nothing completed, where zero records means nothing", func(t *testing.T) {
		notContains(t, RenderBoard(p, withTasks()), "No decisions were recorded")
	})
}

// `kalfa status`, the end-of-run line and the board all go through these, so
// a figure means the same thing wherever it is printed.
func TestCostLabelAndCostCaveat(t *testing.T) {
	t.Run("leaves a reported total bare and says nothing about it", func(t *testing.T) {
		if got := CostLabel(1.5, &state.RunRecord{}, nil); got != "$1.5000" {
			t.Errorf("CostLabel = %q", got)
		}
		if got, ok := CostCaveat(&state.RunRecord{}); ok {
			t.Errorf("CostCaveat = %q, want undefined", got)
		}
	})

	t.Run("marks ~ for an estimate and + only for something unknown", func(t *testing.T) {
		if got := CostLabel(1.5, &state.RunRecord{CostEstimated: ptr(true)}, nil); got != "~$1.5000" {
			t.Errorf("estimated: %q", got)
		}
		if got := CostLabel(1.5, &state.RunRecord{CostIncomplete: ptr(true)}, nil); got != "$1.5000+" {
			t.Errorf("incomplete: %q", got)
		}
		if got := CostLabel(1.5, &state.RunRecord{CostEstimated: ptr(true), CostIncomplete: ptr(true)}, nil); got != "~$1.5000+" {
			t.Errorf("both: %q", got)
		}
	})

	t.Run("explains each mark it uses", func(t *testing.T) {
		estimated, _ := CostCaveat(&state.RunRecord{CostEstimated: ptr(true)})
		matches(t, estimated, `ESTIMATED`)
		notMatches(t, estimated, `UNKNOWN`)
		incomplete, _ := CostCaveat(&state.RunRecord{CostIncomplete: ptr(true)})
		matches(t, incomplete, `floor`)
	})
}

// From tests/replan.test.ts, describe('the board after a replan').
func TestTheBoardAfterAReplan(t *testing.T) {
	t.Run("shows the revision, its reasons, and the retired task", func(t *testing.T) {
		p := mustPlan(t, map[string]any{
			"version": float64(1),
			"goal":    "g",
			"tasks":   []any{taskSpec("T1", "one"), taskSpec("T1b", "one, smaller")},
		})
		run := &state.RunRecord{
			SchemaVersion: 2,
			RunID:         "r",
			StartedAt:     "now",
			PlanPath:      "kalfa.plan.json",
			ActivePlan:    &state.ActivePlan{Path: ".kalfa/runs/r/plan.rev-1.json", Revision: 1},
			Replans: []state.ReplanRecord{{
				Revision: 1,
				At:       "now",
				Trigger:  state.ReplanTrigger{ID: "T1", Title: "one"},
				Outcome:  "revised",
				Summary:  ptr("made it smaller"),
				Changes:  []state.ReplanChange{{Kind: "rewrite", Task: "T1", Into: []string{"T1b"}, Why: "too big"}},
				Retired:  []state.RetiredTask{{ID: "T1", Title: "one"}},
				PlanFile: ptr(".kalfa/runs/r/plan.rev-1.json"),
				Tries:    1,
				CostUsd:  0.2,
			}},
		}
		run.Tasks.Set("T1", &state.TaskRecord{ID: "T1", Status: state.TaskBlocked, Attempts: []state.AttemptRecord{}, Reason: ptr("nope"), CostUsd: 0.1, DurationMs: 1})

		// The revised plan no longer names T1; the board still has to.
		revised := p
		revised.Tasks = []plan.Task{p.Tasks[1]}
		board := RenderBoard(revised, run)
		contains(t, board, "## Plan revised")
		contains(t, board, "**rewrite** T1 -> T1b — too big")
		contains(t, board, "T1: one | blocked, replanned (rev 1)")
		contains(t, board, "### T1: one") // still under Needs you
		contains(t, board, "$0.3000")
		contains(t, board, "a resume follows")

		plain := RenderBoardPlain(revised, run, PlainOptions{})
		matches(t, plain, `\[!\] T1 .*\[replanned, rev 1\]`)
		contains(t, plain, "plan revised 1 time(s)")
	})
}

// From tests/parallel.test.ts, describe('parallel: the board and doctor').
// Only the renderBoardPlain case; the doctor case belongs to G4's doctor.
func TestParallelTheBoardAndDoctor(t *testing.T) {
	t.Run("lists every running task with its worktree", func(t *testing.T) {
		p := mustPlan(t, map[string]any{
			"version": float64(1),
			"goal":    "g",
			"tasks":   []any{taskSpec("T1", "a"), taskSpec("T2", "b"), taskSpec("T3", "c")},
		})
		task := func(id string, status state.TaskStatus, worktree string) *state.TaskRecord {
			rec := &state.TaskRecord{ID: id, Status: status, Attempts: []state.AttemptRecord{}, CostUsd: 0, DurationMs: 0}
			if worktree != "" {
				rec.Worktree = ptr(worktree)
			}
			return rec
		}
		run := &state.RunRecord{SchemaVersion: 2, RunID: "r", StartedAt: "now", PlanPath: "p", Parallel: ptr(2)}
		run.Tasks.Set("T1", task("T1", state.TaskRunning, "/wt/r.tasks/T1-1"))
		run.Tasks.Set("T2", task("T2", state.TaskRunning, "/wt/r.tasks/T2-1"))
		run.Tasks.Set("T3", task("T3", state.TaskPending, ""))
		text := RenderBoardPlain(p, run, PlainOptions{})
		contains(t, text, "running now: 2")
		contains(t, text, "T1  /wt/r.tasks/T1-1")
		contains(t, text, "T2  /wt/r.tasks/T2-1")
	})
}

// WriteBoard has no it(...) of its own in the TypeScript. This checks that it
// writes RenderBoard to TASKS.md, and that it returns the error
// git.CheckedTreePath reports instead of writing through a path it refuses.
func TestWriteBoard(t *testing.T) {
	p := basePlan(t)
	run := baseRun()
	dir := t.TempDir()
	if err := WriteBoard(dir, p, run); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "TASKS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != RenderBoard(p, run) {
		t.Errorf("TASKS.md differs from RenderBoard")
	}
	if err := os.Remove(filepath.Join(dir, "TASKS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "TASKS.md"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := WriteBoard(dir, p, run); err == nil {
		t.Errorf("WriteBoard over a directory named TASKS.md succeeded")
	}
}
