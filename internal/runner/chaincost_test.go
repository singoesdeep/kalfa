package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// This file ports describe('parentRunId in run state') and
// describe('the chain ceiling') of tests/chain-cost.test.ts. SPEC W6:
// policy.max_chain_cost_usd caps a run plus every ancestor reached through
// parentRunId. Ancestor state is injected as files under the temp repo's
// .kalfa/runs/<id>/state.json (ADR 0014); nothing here touches a real
// .kalfa/.
//
// The other describes of that file live elsewhere:
//   - describe('ancestor state') tests internal/state alone and is ported in
//     internal/state/chain_test.go, TestAncestorState.
//   - describe('kalfa status') uses renderStatus and showStatus, and is
//     ported in internal/cli/status_test.go, TestChainCostKalfaStatus.

// chainFixtures is testdata/fixtures/state, read from the repository.
var chainFixtures = filepath.Join("..", "..", "testdata", "fixtures", "state")

// ancestor writes an ancestor run's state where a chain walk looks for it.
func ancestor(t *testing.T, repo, runID string, costUsd float64, parentRunID string) {
	t.Helper()
	record := map[string]any{
		"schemaVersion": 2,
		"runId":         runID,
		"startedAt":     "2026-12-01T00:00:00.000Z",
		"finishedAt":    "2026-12-01T01:00:00.000Z",
		"planPath":      "kalfa.plan.json",
		"tasks": map[string]any{
			"A": map[string]any{"id": "A", "status": "done", "attempts": []any{}, "costUsd": costUsd, "durationMs": 0},
		},
		"replans": []any{},
	}
	if parentRunID != "" {
		record["parentRunId"] = parentRunID
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".kalfa", "runs", runID, "state.json"), string(data))
}

var failingGate = map[string]any{"gates": []any{gate("fails", "exit 1")}}

// withPolicy is `{ ...failingGate, policy }` when gated, `{ policy }` otherwise.
func withPolicy(gated bool, pol map[string]any) map[string]any {
	out := map[string]any{"policy": pol}
	if gated {
		for k, v := range failingGate {
			out[k] = v
		}
	}
	return out
}

func TestChainCostParentRunIDInRunState(t *testing.T) {
	t.Parallel()
	t.Run("is copied from the plan when the run starts", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		ancestor(t, repo, "parent", 0, "")
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, map[string]any{}, []any{task("T1", "only")}, builder, nil, "parent")
		h.run(t)
		if got := deref(h.store.Run().ParentRunID); got != "parent" {
			t.Fatalf("store parentRunId = %q, want parent", got)
		}
		rec, err := state.ReadRunRecord(repo, "")
		if err != nil || rec == nil {
			t.Fatalf("ReadRunRecord: %v, %v", rec, err)
		}
		if got := deref(rec.ParentRunID); got != "parent" {
			t.Fatalf("on-disk parentRunId = %q, want parent", got)
		}
	})

	t.Run("is absent for a plan without one, and old state still loads", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, map[string]any{}, []any{task("T1", "only")}, builder, nil, "")
		h.run(t)
		if p := h.store.Run().ParentRunID; p != nil {
			t.Fatalf("parentRunId = %q, want absent", *p)
		}

		fixture, err := state.ReadStateFile(filepath.Join(chainFixtures, "interrupted-run.state.json"))
		if err != nil || fixture == nil {
			t.Fatalf("ReadStateFile: %v, %v", fixture, err)
		}
		if fixture.Record.RunID != "20261201-152808" {
			t.Fatalf("fixture runId = %q", fixture.Record.RunID)
		}
		if p := fixture.Record.ParentRunID; p != nil {
			t.Fatalf("fixture parentRunId = %q, want absent", *p)
		}
	})

	t.Run("keeps the parent recorded at start on a resume whose plan dropped it", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		ancestor(t, repo, "parent", 0, "")
		builder := newRecorder(building(t, repo, 0.01))
		first := costHarness(t, repo, failingGate, []any{task("T1", "only")}, builder, nil, "parent")
		first.run(t)
		resumed := costHarness(t, repo, failingGate, []any{task("T1", "only")}, builder, nil, "")
		resumed.run(t)
		if got := deref(resumed.store.Run().ParentRunID); got != "parent" {
			t.Fatalf("parentRunId = %q, want parent", got)
		}
	})
}

func TestChainCostTheChainCeiling(t *testing.T) {
	t.Parallel()
	t.Run("stops attempts once this run plus its ancestors reach it, naming the chain cap", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		ancestor(t, repo, "parent", 0.04, "")
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, withPolicy(true, map[string]any{"max_attempts": 3, "max_chain_cost_usd": 0.05}),
			[]any{task("T1", "only")}, builder, nil, "parent")
		summary := h.run(t)

		calls := builder.seen()
		if len(calls) != 1 {
			t.Fatalf("builder calls = %d, want 1", len(calls))
		}
		// What the chain has left is the invocation's own hard limit.
		expectBudget(t, calls, 0, 0.01)
		if summary.StoppedEarly != "chain cost ceiling $0.05 reached" {
			t.Fatalf("stoppedEarly = %q", summary.StoppedEarly)
		}
		rec := h.store.Task("T1")
		if rec.Status != state.TaskBlocked {
			t.Fatalf("status = %q, want blocked", rec.Status)
		}
		expectMatch(t, "reason", deref(rec.Reason), `chain cost ceiling`)
		if deref(rec.StashRef) == "" {
			t.Fatal("stashRef is empty")
		}
		if s := gitIn(t, repo, "status", "--porcelain"); s != "" {
			t.Fatalf("git status = %q, want clean", s)
		}
	})

	t.Run("does not start a review the chain cannot afford, and stops the run", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		ancestor(t, repo, "parent", 0.04, "")
		builder := newRecorder(building(t, repo, 0.01))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, withPolicy(false, map[string]any{"max_chain_cost_usd": 0.05}),
			[]any{task("T1", "first"), task("T2", "second")}, builder, reviewer, "parent")
		summary := h.run(t)

		if n := len(reviewer.seen()); n != 0 {
			t.Fatalf("reviewer calls = %d, want 0", n)
		}
		rec := h.store.Task("T1")
		if rec.Status != state.TaskBlocked {
			t.Fatalf("status = %q, want blocked", rec.Status)
		}
		expectMatch(t, "reason", deref(rec.Reason), `chain cost ceiling`)
		if len(rec.Attempts) == 0 || deref(rec.Attempts[0].StoppedBy) != "cost_ceiling" {
			t.Fatalf("attempts[0].stoppedBy is not cost_ceiling: %+v", rec.Attempts)
		}
		if _, present := h.store.Run().Tasks.Get("T2"); present {
			t.Fatal("T2 has a record, want none")
		}
		expectMatch(t, "stoppedEarly", summary.StoppedEarly, `chain cost ceiling`)
	})

	t.Run("starts nothing when the ancestors alone have spent it", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		ancestor(t, repo, "parent", 0.05, "")
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, withPolicy(false, map[string]any{"max_chain_cost_usd": 0.05}),
			[]any{task("T1", "only")}, builder, nil, "parent")
		summary := h.run(t)
		if n := len(builder.seen()); n != 0 {
			t.Fatalf("builder calls = %d, want 0", n)
		}
		if summary.StoppedEarly != "chain cost ceiling $0.05 reached" {
			t.Fatalf("stoppedEarly = %q", summary.StoppedEarly)
		}
	})

	t.Run("does not retry a builder that stopped at a budget the chain cap set", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		ancestor(t, repo, "parent", 0.02, "")
		build := building(t, repo, 0.02)
		message := "the agent reached the cost budget"
		builder := newRecorder(func(call int) types.AgentRun {
			run := build(call)
			run.Ok, run.BudgetExceeded, run.Error = false, boolPtr(true), &message
			return run
		})
		h := costHarness(t, repo,
			withPolicy(false, map[string]any{"max_attempts": 3, "max_run_cost_usd": 1, "max_chain_cost_usd": 0.05}),
			[]any{task("T1", "only")}, builder, nil, "parent")
		summary := h.run(t)
		calls := builder.seen()
		if len(calls) != 1 {
			t.Fatalf("builder calls = %d, want 1", len(calls))
		}
		expectBudget(t, calls, 0, 0.03)
		if s := h.store.Task("T1").Status; s != state.TaskBlocked {
			t.Fatalf("status = %q, want blocked", s)
		}
		expectMatch(t, "stoppedEarly", summary.StoppedEarly, `chain cost ceiling \$0\.05`)
	})

	t.Run("follows parentRunId through every readable ancestor", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		ancestor(t, repo, "parent", 0.01, "grandparent")
		ancestor(t, repo, "grandparent", 0.02, "")
		builder := newRecorder(building(t, repo, 0.001))
		h := costHarness(t, repo, withPolicy(false, map[string]any{"max_chain_cost_usd": 0.05}),
			[]any{task("T1", "only")}, builder, nil, "parent")
		h.run(t)
		expectBudget(t, builder.seen(), 0, 0.02)
	})

	t.Run("counts a missing ancestor as $0 and warns once", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, withPolicy(true, map[string]any{"max_attempts": 3, "max_chain_cost_usd": 0.05}),
			[]any{task("T1", "first"), task("T2", "second")}, builder, nil, "gone")
		h.run(t)

		calls := builder.seen()
		expectBudget(t, calls, 0, 0.05)
		if len(calls) <= 1 {
			t.Fatalf("builder calls = %d, want more than 1", len(calls))
		}
		var warnings []Event
		for _, e := range h.events.all() {
			if e.Type == "chain_ancestor_missing" {
				warnings = append(warnings, e)
			}
		}
		want := []Event{{Type: "chain_ancestor_missing", Fields: fields{}.add("runId", "gone")}}
		if !reflect.DeepEqual(warnings, want) {
			t.Fatalf("warnings = %#v, want %#v", warnings, want)
		}
		data, err := os.ReadFile(filepath.Join(repo, ".kalfa", "journal.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, `"chain_ancestor_missing"`) {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("journal chain_ancestor_missing lines = %d, want 1", count)
		}
	})

	t.Run("applies to a run with no parent as the run alone", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, withPolicy(true, map[string]any{"max_attempts": 3, "max_chain_cost_usd": 0.015}),
			[]any{task("T1", "only")}, builder, nil, "")
		summary := h.run(t)
		if n := len(builder.seen()); n != 2 {
			t.Fatalf("builder calls = %d, want 2", n)
		}
		expectMatch(t, "stoppedEarly", summary.StoppedEarly, `chain cost ceiling`)
	})

	t.Run("leaves the run ceiling named when it is the one reached", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		ancestor(t, repo, "parent", 0.01, "")
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo,
			withPolicy(true, map[string]any{"max_attempts": 3, "max_run_cost_usd": 0.015, "max_chain_cost_usd": 1}),
			[]any{task("T1", "only")}, builder, nil, "parent")
		summary := h.run(t)
		expectBudget(t, builder.seen(), 0, 0.015)
		expectMatch(t, "stoppedEarly", summary.StoppedEarly, `run cost ceiling`)
	})

	t.Run("is not read at all when not configured", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, map[string]any{}, []any{task("T1", "only")}, builder, nil, "gone")
		h.run(t)
		calls := builder.seen()
		if len(calls) == 0 {
			t.Fatal("the builder was never called")
		}
		if calls[0].MaxBudgetUsd != nil {
			t.Fatalf("maxBudgetUsd = %v, want absent", *calls[0].MaxBudgetUsd)
		}
		if _, found := h.events.find("chain_ancestor_missing", nil); found {
			t.Fatal("chain_ancestor_missing was emitted")
		}
	})
}
