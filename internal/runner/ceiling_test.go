package runner

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports tests/ceiling.test.ts. The cost ceiling used to be checked
// between tasks and nowhere else, so one task's retries and reviews could
// spend straight through it. These pin the checks that now happen before
// every attempt and every review, and that a ceiling hit mid-task ends the
// run the way an interrupted task does: work stashed, task blocked,
// stoppedEarly saying why.

// recorder is a stub that records the options each call received; step is
// given the 1-based call number.
type recorder struct {
	mu    sync.Mutex
	calls []agents.InvokeOptions
	step  func(call int) types.AgentRun
}

func newRecorder(step func(call int) types.AgentRun) *recorder { return &recorder{step: step} }

func (r *recorder) Provider() string { return "claude" }
func (r *recorder) Label() string    { return "stub" }

func (r *recorder) Invoke(_ context.Context, _ string, opts agents.InvokeOptions) (types.AgentRun, error) {
	r.mu.Lock()
	r.calls = append(r.calls, opts)
	n := len(r.calls)
	r.mu.Unlock()
	return r.step(n), nil
}

func (r *recorder) seen() []agents.InvokeOptions {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agents.InvokeOptions(nil), r.calls...)
}

// building is a builder that edits work.txt and reports cost.
func building(t *testing.T, repo string, cost float64) func(int) types.AgentRun {
	return func(call int) types.AgentRun {
		writeFile(t, filepath.Join(repo, "work.txt"), "attempt "+strconv.Itoa(call)+"\n")
		return types.AgentRun{Text: "done", Ok: true, CostUsd: cost, CostKnown: boolPtr(true), DurationMs: 1, ToolEventsSupported: true}
	}
}

func cleanReview() types.AgentRun {
	return types.AgentRun{Text: `{"findings":[]}`, Ok: true, CostUsd: 0, CostKnown: boolPtr(true), DurationMs: 1}
}

// closeTo is vitest's toBeCloseTo(expected, digits).
func closeTo(actual, expected float64, digits int) bool {
	return math.Abs(actual-expected) < math.Pow(10, -float64(digits))/2
}

// budgetOf is calls[i]?.maxBudgetUsd, and whether it was there at all.
func budgetOf(calls []agents.InvokeOptions, i int) (float64, bool) {
	if i >= len(calls) || calls[i].MaxBudgetUsd == nil {
		return 0, false
	}
	return *calls[i].MaxBudgetUsd, true
}

func expectBudget(t *testing.T, calls []agents.InvokeOptions, i int, want float64) {
	t.Helper()
	got, present := budgetOf(calls, i)
	if !present {
		t.Fatalf("call %d: maxBudgetUsd is absent, want %v", i, want)
	}
	if !closeTo(got, want, 10) {
		t.Fatalf("call %d: maxBudgetUsd = %v, want %v", i, got, want)
	}
}

type costRun struct {
	runner  *Runner
	store   *state.StateStore
	journal *journal.Journal
	events  *eventLog
}

func (h costRun) run(t *testing.T) RunSummary {
	t.Helper()
	summary, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return summary
}

// costHarness is the harness of tests/ceiling.test.ts and
// tests/chain-cost.test.ts: a claude builder, a codex reviewer when one is
// given, policy.review on exactly when it is, and the plan's parentRunId
// when parentRunID is not empty.
func costHarness(t *testing.T, repo string, configOver map[string]any, tasks []any,
	builder, reviewer agents.Invoker, parentRunID string) costRun {
	t.Helper()
	agentsCfg := map[string]any{"builder": map[string]any{"provider": "claude"}}
	if reviewer != nil {
		agentsCfg["reviewer"] = map[string]any{"provider": "codex"}
	}
	raw := map[string]any{"agents": agentsCfg, "gates": []any{}}
	for k, v := range configOver {
		raw[k] = v
	}
	pol := map[string]any{"review": reviewer != nil}
	if over, ok := configOver["policy"].(map[string]any); ok {
		for k, v := range over {
			pol[k] = v
		}
	}
	raw["policy"] = pol
	cfg, issues := config.Parse(raw)
	if len(issues) > 0 {
		t.Fatalf("config: %s", validation.FormatValidationErrors(issues))
	}
	rawPlan := map[string]any{"version": 1, "goal": "test", "tasks": tasks}
	if parentRunID != "" {
		rawPlan["parentRunId"] = parentRunID
	}
	p, issues := plan.ParsePlan(rawPlan)
	if len(issues) > 0 {
		t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
	}
	store, err := state.NewStateStore(repo, "testrun", "plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(repo, "testrun", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	events := &eventLog{}
	r := New(Options{
		Cwd:      repo,
		Config:   cfg,
		Plan:     p,
		PlanPath: "plan.json",
		RunID:    "testrun",
		Store:    store,
		Journal:  j,
		OnEvent:  events.add,
		MakeInvoker: func(role string) agents.Invoker {
			if role == "builder" {
				return builder
			}
			if reviewer == nil {
				t.Fatalf("unexpected invoker role %q", role)
			}
			return reviewer
		},
	})
	return costRun{runner: r, store: store, journal: j, events: events}
}

func expectMatch(t *testing.T, what, got, pattern string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(got) {
		t.Fatalf("%s = %q, want a match for /%s/", what, got, pattern)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestCeilingTheRunCeilingIsCheckedBeforeEveryAttempt(t *testing.T) {
	t.Parallel()
	t.Run("stops retrying once the run has spent its ceiling, and says so", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, map[string]any{
			"gates":  []any{gate("fails", "exit 1")},
			"policy": map[string]any{"max_attempts": 3, "max_run_cost_usd": 0.015},
		}, []any{task("T1", "only")}, builder, nil, "")

		summary := h.run(t)

		// Attempt 2 still had half a cent left; attempt 3 had nothing.
		if n := len(builder.seen()); n != 2 {
			t.Fatalf("builder calls = %d, want 2", n)
		}
		expectMatch(t, "stoppedEarly", summary.StoppedEarly, `run cost ceiling`)
		rec := h.store.Task("T1")
		if rec.Status != state.TaskBlocked {
			t.Fatalf("status = %q, want blocked", rec.Status)
		}
		expectMatch(t, "reason", deref(rec.Reason), `cost ceiling`)
		// Interrupted work is stashed, the same as any blocked task's.
		if deref(rec.StashRef) == "" {
			t.Fatal("stashRef is empty")
		}
		if s := gitIn(t, repo, "status", "--porcelain"); s != "" {
			t.Fatalf("git status = %q, want clean", s)
		}
	})

	t.Run("hands each claude call what is left as its own hard limit", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, map[string]any{
			"gates":  []any{gate("fails", "exit 1")},
			"policy": map[string]any{"max_attempts": 2, "max_run_cost_usd": 0.05},
		}, []any{task("T1", "only")}, builder, nil, "")
		h.run(t)
		calls := builder.seen()
		expectBudget(t, calls, 0, 0.05)
		expectBudget(t, calls, 1, 0.04)
	})

	t.Run("passes no budget at all when no ceiling is configured", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		h := costHarness(t, repo, map[string]any{}, []any{task("T1", "only")}, builder, nil, "")
		h.run(t)
		calls := builder.seen()
		if len(calls) == 0 {
			t.Fatal("the builder was never called")
		}
		if calls[0].MaxBudgetUsd != nil {
			t.Fatalf("maxBudgetUsd = %v, want absent", *calls[0].MaxBudgetUsd)
		}
	})
}

func TestCeilingTheRunCeilingIsCheckedBeforeEveryReview(t *testing.T) {
	t.Parallel()
	t.Run("does not start a review the run cannot afford, and keeps the builder spend", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_run_cost_usd": 0.01}},
			[]any{task("T1", "first"), task("T2", "second")}, builder, reviewer, "")

		summary := h.run(t)

		if n := len(reviewer.seen()); n != 0 {
			t.Fatalf("reviewer calls = %d, want 0", n)
		}
		if got := h.store.TotalCostUsd(); !closeTo(got, 0.01, 10) {
			t.Fatalf("totalCostUsd = %v, want 0.01", got)
		}
		rec := h.store.Task("T1")
		if rec.Status != state.TaskBlocked {
			t.Fatalf("status = %q, want blocked", rec.Status)
		}
		expectMatch(t, "reason", deref(rec.Reason), `run cost ceiling`)
		if deref(rec.StashRef) == "" {
			t.Fatal("stashRef is empty")
		}
		// The board says why there are no findings, not "the reviewer could not be read".
		if len(rec.Attempts) == 0 || deref(rec.Attempts[0].StoppedBy) != "cost_ceiling" {
			t.Fatalf("attempts[0].stoppedBy is not cost_ceiling: %+v", rec.Attempts)
		}
		board := readText(t, filepath.Join(repo, "TASKS.md"))
		if !regexp.MustCompile(regexp.QuoteMeta("stopped by the cost ceiling before review")).MatchString(board) {
			t.Fatalf("TASKS.md does not say the cost ceiling stopped the review:\n%s", board)
		}
		// The run stopped: the second task never started.
		if _, present := h.store.Run().Tasks.Get("T2"); present {
			t.Fatal("T2 has a record, want none")
		}
		expectMatch(t, "stoppedEarly", summary.StoppedEarly, `run cost ceiling`)
	})

	t.Run("gives the reviewer the remainder after the builder", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		reviewer := newRecorder(func(int) types.AgentRun { return cleanReview() })
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_run_cost_usd": 0.05}},
			[]any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		expectBudget(t, reviewer.seen(), 0, 0.04)
	})
}

func TestCeilingACeilingHitByTheAgentItself(t *testing.T) {
	t.Parallel()
	// claude stopped at its --max-budget-usd. Another attempt would be stopped
	// again; that is the ceiling, not a code failure to retry.
	t.Run("does not retry a builder that stopped at its budget", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		build := building(t, repo, 0.02)
		message := "the agent reached the cost budget"
		builder := newRecorder(func(call int) types.AgentRun {
			run := build(call)
			run.Ok, run.BudgetExceeded, run.Error = false, boolPtr(true), &message
			return run
		})
		h := costHarness(t, repo, map[string]any{"policy": map[string]any{"max_attempts": 3, "max_run_cost_usd": 0.05}},
			[]any{task("T1", "only")}, builder, nil, "")
		summary := h.run(t)
		if n := len(builder.seen()); n != 1 {
			t.Fatalf("builder calls = %d, want 1", n)
		}
		if s := h.store.Task("T1").Status; s != state.TaskBlocked {
			t.Fatalf("status = %q, want blocked", s)
		}
		expectMatch(t, "stoppedEarly", summary.StoppedEarly, `run cost ceiling`)
	})
}

func TestCeilingTheTaskCeiling(t *testing.T) {
	t.Parallel()
	t.Run("blocks the task that reaches it and lets the run carry on", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(func(call int) types.AgentRun {
			name := "b.txt"
			if call <= 2 {
				name = "a.txt"
			}
			writeFile(t, filepath.Join(repo, name), strconv.Itoa(call)+"\n")
			return types.AgentRun{Text: "done", Ok: true, CostUsd: 0.01, CostKnown: boolPtr(true), DurationMs: 1, ToolEventsSupported: true}
		})
		h := costHarness(t, repo, map[string]any{
			"gates":  []any{gate("only-b", `node -e "process.exit(require('fs').existsSync('b.txt')?0:1)"`)},
			"policy": map[string]any{"max_attempts": 3, "max_task_cost_usd": 0.015},
		}, []any{task("T1", "expensive"), task("T2", "cheap")}, builder, nil, "")

		summary := h.run(t)

		t1 := h.store.Task("T1")
		if t1.Status != state.TaskBlocked {
			t.Fatalf("T1 status = %q, want blocked", t1.Status)
		}
		expectMatch(t, "reason", deref(t1.Reason), `task cost ceiling`)
		if len(t1.Attempts) != 2 {
			t.Fatalf("T1 attempts = %d, want 2", len(t1.Attempts))
		}
		if s := h.store.Task("T2").Status; s != state.TaskDone {
			t.Fatalf("T2 status = %q, want done", s)
		}
		if summary.StoppedEarly != "" {
			t.Fatalf("stoppedEarly = %q, want none", summary.StoppedEarly)
		}
	})
}

func TestCeilingTheBuilderIsMechanicallyDeniedIrreversibleCommands(t *testing.T) {
	t.Parallel()
	t.Run("receives the deny list on every call, and none when it is switched off", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		on := newRecorder(building(t, repo, 0))
		costHarness(t, repo, map[string]any{}, []any{task("T1", "only")}, on, nil, "").run(t)
		if calls := on.seen(); len(calls) == 0 || !reflect.DeepEqual(calls[0].DenyCommands, config.DefaultDenyCommands) {
			t.Fatalf("denyCommands = %v, want %v", calls, config.DefaultDenyCommands)
		}

		if err := os.RemoveAll(filepath.Join(repo, ".kalfa")); err != nil {
			t.Fatal(err)
		}
		off := newRecorder(building(t, repo, 0))
		second := costHarness(t, repo, map[string]any{"policy": map[string]any{"deny_commands": []any{}}},
			[]any{task("T9", "other")}, off, nil, "")
		second.run(t)
		calls := off.seen()
		if len(calls) == 0 || calls[0].DenyCommands == nil || len(calls[0].DenyCommands) != 0 {
			t.Fatalf("denyCommands = %#v, want []", calls)
		}
	})
}

func TestCeilingCostQualityReachesTheRunRecord(t *testing.T) {
	t.Parallel()
	t.Run("marks a run with an estimated cost, without calling it incomplete", func(t *testing.T) {
		t.Parallel()
		repo := newRunnerRepo(t)
		builder := newRecorder(building(t, repo, 0.01))
		estimated := types.CostEstimated
		reviewer := newRecorder(func(int) types.AgentRun {
			run := cleanReview()
			run.CostUsd, run.CostQuality = 0.02, &estimated
			return run
		})
		h := costHarness(t, repo, map[string]any{}, []any{task("T1", "only")}, builder, reviewer, "")
		h.run(t)
		if v := h.store.Run().CostEstimated; v == nil || !*v {
			t.Fatal("costEstimated is not true")
		}
		if v := h.store.Run().CostIncomplete; v != nil {
			t.Fatalf("costIncomplete = %v, want absent", *v)
		}
		if got := h.store.TotalCostUsd(); !closeTo(got, 0.03, 10) {
			t.Fatalf("totalCostUsd = %v, want 0.03", got)
		}
	})
}
