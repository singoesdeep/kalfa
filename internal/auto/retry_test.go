package auto

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/runner"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// A round that leaves tasks blocked or skipped does not converge: its
// follow-up retries them with the block reason in the prompt, and a retry
// that stays blocked ends the chain stalled (ADR 0322).
func TestAutopilotRetriesBlockedTasks(t *testing.T) {
	t.Parallel()

	// setup writes a plan where T2 depends on T1 and has the builder fail
	// T1 the first failures times it is asked to build it. It returns the
	// prompts each task's builder was given, in order.
	setup := func(t *testing.T, failures int) (*fixture, Options, func(id string) []string) {
		f := newFixture(t)
		text, err := json.Marshal(map[string]any{"version": 1, "goal": "Build the seed", "tasks": []any{
			map[string]any{"id": "T1", "title": "Build T1", "details": "Write the seed."},
			map[string]any{"id": "T2", "title": "Build T2", "deps": []string{"T1"}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		f.writeFile(filepath.Join(f.cwd, "kalfa.plan.json"), string(text))
		var mu sync.Mutex
		prompts := map[string][]string{}
		failed := 0
		f.buildFailure = func(prompt string) *types.AgentRun {
			mu.Lock()
			defer mu.Unlock()
			// T2's prompt names T1 among the work completed so far.
			id := "T1"
			if strings.Contains(prompt, "Build T2") {
				id = "T2"
			}
			prompts[id] = append(prompts[id], prompt)
			if id != "T1" || failed >= failures {
				return nil
			}
			failed++
			message := "the seed would not compile"
			return &types.AgentRun{Text: message, Error: &message, CostKnown: boolPtr(true), DurationMs: 1}
		}
		// No findings in any round: only the blocked work keeps the chain going.
		opts := f.options(func(runner.Options) []finding { return nil },
			overrides{policy: map[string]any{"max_attempts": 1, "abort_after_consecutive_blocks": 3}}, true, nil)
		return f, opts, func(id string) []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(prompts[id])
		}
	}

	t.Run("retries a blocked task and the task skipped behind it, with the block reason in the prompt", func(t *testing.T) {
		t.Parallel()
		f, opts, prompts := setup(t, 1)
		result := run(t, opts)
		wantReason(t, result, state.EndConverged, 1)
		chain := f.chain()
		first := chain.Runs[0]
		if len(first.Blocked) != 1 || first.Blocked[0].TaskID != "T1" || !slices.Equal(first.Skipped, []string{"T2"}) {
			t.Fatalf("round 0 blocked = %+v, skipped = %v", first.Blocked, first.Skipped)
		}
		reason := optText(first.Blocked[0].Reason)
		if reason == "" {
			t.Fatal("round 0 recorded no block reason")
		}
		t1 := prompts("T1")
		if len(t1) != 2 {
			t.Fatalf("T1 built %d times, want 2", len(t1))
		}
		retry := t1[1]
		wantContains(t, retry, "Write the seed.")
		wantContains(t, retry, "blocked this task")
		wantContains(t, retry, reason)
		if t2 := prompts("T2"); len(t2) != 1 || !strings.Contains(t2[0], "skipped this task") {
			t.Fatalf("T2 prompts = %q", t2)
		}
		second := chain.Runs[1]
		if len(second.Unfinished(1)) != 0 || second.Done != 2 {
			t.Fatalf("round 1 = %+v", second)
		}
		if len(result.Unfinished) != 0 {
			t.Fatalf("unfinished = %v", result.Unfinished)
		}
	})

	t.Run("ends stalled when the retried task stays blocked", func(t *testing.T) {
		t.Parallel()
		f, opts, prompts := setup(t, 100)
		result := run(t, opts)
		wantReason(t, result, state.EndStalled, 1)
		wantContains(t, optText(result.Detail), "T1")
		if !slices.Equal(result.Unfinished, []string{"T1", "T2"}) {
			t.Fatalf("unfinished = %v", result.Unfinished)
		}
		chain := f.chain()
		if len(chain.Runs) != 2 || !slices.Equal(chain.Runs[1].Unfinished(1), []string{"T1", "T2"}) {
			t.Fatalf("runs = %+v", chain.Runs)
		}
		if n := len(prompts("T1")); n != 2 {
			t.Fatalf("T1 built %d times, want 2", n)
		}
		if end := chain.EndReason; end == nil || *end != state.EndStalled {
			t.Fatalf("endReason = %v", end)
		}
		wantContains(t, f.report(result), "still blocked or skipped after a retry: T1, T2")
	})
}

// A task a replan retired stays blocked in the run record, but its
// replacements carry the work: it is not unfinished, and a round whose
// replacements finished converges.
func TestCaptureTasksLeavesReplacedTasksOut(t *testing.T) {
	t.Parallel()
	record := &state.RunRecord{}
	reason := "gate failed"
	record.Tasks.Set("T1", &state.TaskRecord{ID: "T1", Status: state.TaskBlocked, Reason: &reason})
	record.Tasks.Set("T1a", &state.TaskRecord{ID: "T1a", Status: state.TaskDone})
	record.Tasks.Set("T2", &state.TaskRecord{ID: "T2", Status: state.TaskBlocked, Reason: &reason})
	record.Replans = []state.ReplanRecord{{Revision: 1, Retired: []state.RetiredTask{{ID: "T1"}}}}
	chain := &state.ChainState{Settings: config.Autopilot{MaxRounds: 3, StallRounds: 2}, Runs: []state.AutoRound{{}}}
	captureTasks(&chain.Runs[0], record, nil)
	if got := chain.Runs[0].Unfinished(0); !slices.Equal(got, []string{"T2"}) {
		t.Fatalf("unfinished = %v", got)
	}
	if len(chain.Runs[0].Blocked) != 2 {
		t.Fatalf("blocked = %+v, want both kept for the report", chain.Runs[0].Blocked)
	}
	if limit := chainLimit(chain, 0, true); limit != "" {
		t.Fatalf("limit = %s, want none while T2 is blocked", limit)
	}
	record.Tasks.Set("T2", &state.TaskRecord{ID: "T2", Status: state.TaskDone})
	captureTasks(&chain.Runs[0], record, nil)
	if limit := chainLimit(chain, 0, true); limit != state.EndConverged {
		t.Fatalf("limit = %s, want converged", limit)
	}
}

// A task that landed unreviewed because its review could not run for
// budget (ADR 0323) is done, and the follow-up still collects the run.
func TestAutopilotFollowsUpATaskLandedUnreviewed(t *testing.T) {
	t.Parallel()
	gate := []any{map[string]any{"name": "ok", "run": `node -e "process.exit(0)"`}}
	t.Run("the review stopped at its budget", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		message := "the agent reached the cost budget"
		f.reviewOverride = func() *types.AgentRun {
			return &types.AgentRun{Ok: false, CostUsd: 0.01, CostKnown: boolPtr(true), DurationMs: 1,
				BudgetExceeded: boolPtr(true), Error: &message}
		}
		result := run(t, f.options(nil, overrides{gates: gate, policy: map[string]any{"max_attempts": 1}}, true, nil))
		wantReason(t, result, state.EndConverged, 0)
		if rec := task(f.record(), "T1"); rec == nil || rec.Status != state.TaskDone ||
			optText(rec.Attempts[0].StoppedBy) != "review_budget" {
			t.Fatalf("T1 = %+v", rec)
		}
	})
	t.Run("the review never started", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		// The builder's 0.01 uses up the run ceiling before the review; with
		// no task after it the run is not stopped early.
		result := run(t, f.options(nil, overrides{gates: gate, policy: map[string]any{"max_run_cost_usd": 0.01}}, true, nil))
		wantReason(t, result, state.EndConverged, 0)
		if rec := task(f.record(), "T1"); rec == nil || rec.Status != state.TaskDone ||
			optText(rec.Attempts[0].StoppedBy) != "review_budget" {
			t.Fatalf("T1 = %+v", rec)
		}
	})
}
