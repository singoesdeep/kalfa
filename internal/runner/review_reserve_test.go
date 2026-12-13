package runner

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// policy.review_budget_share (ADR 0323): the builder's budget leaves the
// review its reserve of the task ceiling, and a review that cannot run for
// budget does not cost work whose gates passed.

// passingGate is a gate that always passes.
func passingGate() map[string]any {
	return gate("ok", `node -e "process.exit(0)"`)
}

func TestReviewReserve(t *testing.T) {
	t.Parallel()

	t.Run("without review_budget_share the builder gets 80% of the task ceiling and the review the rest", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 7.5))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_task_cost_usd": 10}},
			[]any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		expectBudget(t, builder.seen(), 0, 8)
		expectBudget(t, reviewer.seen(), 0, 2.5)
		if s := h.store.Task("T1").Status; s != state.TaskDone {
			t.Fatalf("status = %q, want done", s)
		}
	})

	t.Run("the review gets at least the reserve when the builder overshoots into it", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 9.5))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_task_cost_usd": 10}},
			[]any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		expectBudget(t, builder.seen(), 0, 8)
		expectBudget(t, reviewer.seen(), 0, 2)
	})

	t.Run("review_budget_share sets the reserve", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 1))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_task_cost_usd": 12, "review_budget_share": 0.5}},
			[]any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		expectBudget(t, builder.seen(), 0, 6)
		expectBudget(t, reviewer.seen(), 0, 11)
	})

	t.Run("a run ceiling below the builder's share still binds the builder", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 1))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_task_cost_usd": 10, "max_run_cost_usd": 5}},
			[]any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		expectBudget(t, builder.seen(), 0, 5)
		expectBudget(t, reviewer.seen(), 0, 4)
	})

	t.Run("a task that is not reviewed keeps no reserve", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 1))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_task_cost_usd": 10}},
			[]any{task("T1", "only", "review", false)}, builder, reviewer, "")
		h.run(t)
		expectBudget(t, builder.seen(), 0, 10)
		if n := len(reviewer.seen()); n != 0 {
			t.Fatalf("reviewer calls = %d, want 0", n)
		}
	})

	t.Run("a retry with only the reserve left stops at the task ceiling", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		message := "worker failed"
		builder := newRecorder(func(call int) types.AgentRun {
			run := building(t, repo, 8)(call)
			run.Ok, run.Error = false, &message
			return run
		})
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_task_cost_usd": 10, "max_attempts": 3}},
			[]any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		if n := len(builder.seen()); n != 1 {
			t.Fatalf("builder calls = %d, want 1", n)
		}
		rec := h.store.Task("T1")
		if rec.Status != state.TaskBlocked {
			t.Fatalf("status = %q, want blocked", rec.Status)
		}
		expectMatch(t, "reason", deref(rec.Reason), `review reserve`)
	})
}

func TestReviewThatCannotRunForBudget(t *testing.T) {
	t.Parallel()

	t.Run("a review stopped at its budget lands work whose gates passed, reported as unreviewed", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 7))
		message := "codex killed: estimated cost passed the budget"
		reviewer := newRecorder(func(int) types.AgentRun {
			return types.AgentRun{Ok: false, CostUsd: 3, CostKnown: boolPtr(true), DurationMs: 1,
				BudgetExceeded: boolPtr(true), Error: &message}
		})
		h := costHarness(t, repo, map[string]any{
			"gates":  []any{passingGate()},
			"policy": map[string]any{"max_task_cost_usd": 10, "max_attempts": 1},
		}, []any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		rec := h.store.Task("T1")
		if rec.Status != state.TaskDone {
			t.Fatalf("status = %q (reason %q), want done", rec.Status, deref(rec.Reason))
		}
		if len(rec.Attempts) != 1 || deref(rec.Attempts[0].StoppedBy) != "review_budget" ||
			rec.Attempts[0].Outcome != state.OutcomePassed {
			t.Fatalf("attempts = %+v", rec.Attempts)
		}
		found := false
		for _, event := range h.journal.Read() {
			if event["type"] == "review_unaffordable" && event["taskId"] == "T1" {
				found = true
				expectMatch(t, "reason", event["reason"].(string), `^landed unreviewed: the review reached its budget`)
			}
		}
		if !found {
			t.Fatal("no review_unaffordable event")
		}
		if board := readText(t, filepath.Join(repo, "TASKS.md")); !strings.Contains(board, "landed unreviewed (review budget)") {
			t.Fatalf("TASKS.md does not say T1 landed unreviewed:\n%s", board)
		}
	})

	t.Run("a review the run cannot afford lands work whose gates passed", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{
			"gates":  []any{passingGate()},
			"policy": map[string]any{"max_run_cost_usd": 0.01},
		}, []any{task("T1", "first"), task("T2", "second")}, builder, reviewer, "")
		summary := h.run(t)
		if n := len(reviewer.seen()); n != 0 {
			t.Fatalf("reviewer calls = %d, want 0", n)
		}
		rec := h.store.Task("T1")
		if rec.Status != state.TaskDone || deref(rec.Attempts[0].StoppedBy) != "review_budget" {
			t.Fatalf("T1 = %q, attempts %+v", rec.Status, rec.Attempts)
		}
		// The run ceiling still stops the run before the next task.
		if _, present := h.store.Run().Tasks.Get("T2"); present {
			t.Fatal("T2 has a record, want none")
		}
		expectMatch(t, "stoppedEarly", summary.StoppedEarly, `run cost ceiling`)
	})

	t.Run("a review stopped at its budget still blocks work no gate proved", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 7))
		message := "the agent reached the cost budget"
		reviewer := newRecorder(func(int) types.AgentRun {
			return types.AgentRun{Ok: false, CostUsd: 3, CostKnown: boolPtr(true), DurationMs: 1,
				BudgetExceeded: boolPtr(true), Error: &message}
		})
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_task_cost_usd": 10, "max_attempts": 1}},
			[]any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		if s := h.store.Task("T1").Status; s != state.TaskBlocked {
			t.Fatalf("status = %q, want blocked", s)
		}
	})
}
