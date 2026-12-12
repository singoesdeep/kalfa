package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/journal"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// This file ports tests/provider-unavailable.test.ts.
//
// Not here:
//   - describe('provider diagnostics') is agents parsing, ported in
//     internal/agents (failure_test.go and parse_test.go).
//   - 'prints the provider stop once, sends a failed notification, and
//     accepts --run-id' spawns the CLI: G5.
//   - 'stops parallel dispatch and leaves paused lanes pending for a resume'
//     and 'pauses a lane whose review fails after another lane stopped the
//     run' run parallel lanes: G3b (lanes).

const (
	oauth  = "Failed to authenticate: OAuth session expired and could not be refreshed"
	minute = int64(60_000)
)

// providerClock is the TypeScript harness's providerClock: sleeps are
// recorded and advance Now, so no test waits for real.
type providerClock struct {
	now   int64
	waits []int64
}

func newProviderClock(t *testing.T) *providerClock {
	t.Helper()
	start, err := time.Parse(time.RFC3339, "2026-12-05T16:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	return &providerClock{now: start.UnixMilli(), waits: []int64{}}
}

func (c *providerClock) clock() agents.ProviderClock {
	return agents.ProviderClock{
		Now: func() int64 { return c.now },
		Sleep: func(_ context.Context, ms int64) error {
			c.waits = append(c.waits, ms)
			c.now += ms
			return nil
		},
	}
}

func minutes(ns ...int64) []int64 {
	out := []int64{}
	for _, n := range ns {
		out = append(out, n*minute)
	}
	return out
}

// newProviderRepo is the beforeEach: a repository with one empty commit.
func newProviderRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	providerTemplate.copyTo(t, repo)
	return repo
}

// providerConfig is config(minutes, review). A nil minutes leaves the
// policy default.
func providerConfig(t *testing.T, waitMinutes *float64, review bool) config.Config {
	t.Helper()
	agentsCfg := map[string]any{"builder": map[string]any{"provider": "claude"}}
	if review {
		agentsCfg["reviewer"] = map[string]any{"provider": "codex"}
	}
	pol := map[string]any{"review": review, "max_attempts": 1, "abort_after_consecutive_blocks": 1}
	if waitMinutes != nil {
		pol["provider_wait_minutes"] = *waitMinutes
	}
	return parseRaw(t, map[string]any{"gates": []any{}, "agents": agentsCfg, "policy": pol})
}

func parseRaw(t *testing.T, raw map[string]any) config.Config {
	t.Helper()
	c, issues := config.Parse(raw)
	if len(issues) > 0 {
		t.Fatalf("config: %s", validation.FormatValidationErrors(issues))
	}
	return c
}

func waitFor(n float64) *float64 { return &n }

func parsePlan(t *testing.T, raw map[string]any) plan.Plan {
	t.Helper()
	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		t.Fatalf("plan: %s", validation.FormatValidationErrors(issues))
	}
	return p
}

// twoTasks is the test file's plan: T2 depends on T1.
func twoTasks(t *testing.T) plan.Plan {
	return parsePlan(t, map[string]any{
		"version": 1, "goal": "Build two tasks",
		"tasks": []any{task("T1", "First"), task("T2", "Second", "deps", []any{"T1"})},
	})
}

type providerOverrides struct {
	runID       string
	config      *config.Config
	plan        *plan.Plan
	makeInvoker func(role string) agents.Invoker
}

type providerRun struct {
	runner  *Runner
	store   *state.StateStore
	journal *journal.Journal
}

func (h providerRun) run(t *testing.T) RunSummary {
	t.Helper()
	summary, err := h.runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return summary
}

func (h providerRun) events(typ string) []map[string]any {
	out := []map[string]any{}
	for _, e := range h.journal.Read() {
		if e["type"] == typ {
			out = append(out, e)
		}
	}
	return out
}

// providerHarness is harness() of the test file. A nil makeInvoker is the
// real invoker, which the fake CLIs on PATH answer.
func providerHarness(t *testing.T, repo string, clock *providerClock, o providerOverrides) providerRun {
	t.Helper()
	runID := o.runID
	if runID == "" {
		runID = "provider-test"
	}
	cfg := providerConfig(t, nil, false)
	if o.config != nil {
		cfg = *o.config
	}
	p := twoTasks(t)
	if o.plan != nil {
		p = *o.plan
	}
	store, err := state.NewStateStore(repo, runID, "kalfa.plan.json", "", state.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(repo, runID, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := New(Options{
		Cwd: repo, Config: cfg, Plan: p, PlanPath: "kalfa.plan.json", RunID: runID, Store: store, Journal: j,
		ProviderClock: clock.clock(),
		MakeInvoker:   o.makeInvoker,
	})
	return providerRun{runner: r, store: store, journal: j}
}

func success() types.AgentRun {
	return types.AgentRun{Text: "done", Ok: true, CostUsd: 0, CostKnown: boolPtr(true), DurationMs: 1, ToolEventsSupported: false}
}

// worker is worker() of the test file: an invoker whose every call is build.
type worker struct {
	provider string
	build    func(opts agents.InvokeOptions, prompt string) types.AgentRun
}

func (w *worker) Provider() string { return w.provider }
func (w *worker) Label() string    { return w.provider }
func (w *worker) Invoke(_ context.Context, prompt string, opts agents.InvokeOptions) (types.AgentRun, error) {
	return w.build(opts, prompt), nil
}

func claudeWorker(build func(opts agents.InvokeOptions, prompt string) types.AgentRun) func(string) agents.Invoker {
	w := &worker{provider: "claude", build: build}
	return func(string) agents.Invoker { return w }
}

func providerError(t *testing.T, message string) types.AgentRun {
	failure := agents.ClassifyProviderFailure(message)
	if failure == nil {
		t.Fatalf("unrecognised test failure: %s", message)
	}
	run := success()
	run.Ok = false
	run.Text = message
	run.ProviderFailure = failure
	return run
}

// writeChange writes HEAD of the repository into work.txt in the agent's
// directory, so every call has something to commit.
func writeChange(t *testing.T, repo string) func(opts agents.InvokeOptions) types.AgentRun {
	return func(opts agents.InvokeOptions) types.AgentRun {
		writeFile(t, filepath.Join(opts.Cwd, "work.txt"), gitIn(t, repo, "rev-parse", "HEAD"))
		return success()
	}
}

func jsonLine(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// orderedResult is the raw Claude result of the test file, with its keys in
// the TypeScript literal's order.
type orderedResult struct {
	Type           string  `json:"type"`
	Result         string  `json:"result"`
	TerminalReason string  `json:"terminal_reason"`
	IsError        bool    `json:"is_error"`
	TotalCostUsd   float64 `json:"total_cost_usd"`
}

func expectCounts(t *testing.T, got map[state.TaskStatus]int, want map[state.TaskStatus]int) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("counts = %v, want %v to match", got, want)
		}
	}
}

func expectWaits(t *testing.T, clock *providerClock, want []int64) {
	t.Helper()
	if !reflect.DeepEqual(clock.waits, want) {
		t.Fatalf("waits = %v, want %v", clock.waits, want)
	}
}

func expectStopped(t *testing.T, summary RunSummary, want string) {
	t.Helper()
	if summary.StoppedEarly != want {
		t.Fatalf("stoppedEarly = %q, want %q", summary.StoppedEarly, want)
	}
}

// Sequential: fakeProvider scripts the fake claude through t.Setenv (PATH and
// the fake-CLI variables), which changes the whole process's environment.
func TestProviderStopsOnTheRealClaudeOAuthResultAndResumesTheSameRun(t *testing.T) {
	repo := newProviderRepo(t)
	clock := newProviderClock(t)
	raw := orderedResult{Type: "result", Result: oauth + "\nMore detail", TerminalReason: "api_error", IsError: true}
	fakeProvider(t, "claude", jsonLine(t, raw)+"\n", "", 0)

	h := providerHarness(t, repo, clock, providerOverrides{})
	summary := h.run(t)
	expectStopped(t, summary, "provider unavailable: claude: "+oauth)
	expectCounts(t, summary.Counts, map[state.TaskStatus]int{
		state.TaskPending: 2, state.TaskBlocked: 0, state.TaskSkipped: 0, state.TaskRunning: 0,
	})
	if n := len(h.store.Task("T1").Attempts); n != 0 {
		t.Fatalf("T1 attempts = %d, want 0", n)
	}
	if n := len(h.store.Task("T2").Attempts); n != 0 {
		t.Fatalf("T2 attempts = %d, want 0", n)
	}
	expectWaits(t, clock, []int64{})
	if n := len(h.events("provider_unavailable")); n != 1 {
		t.Fatalf("provider_unavailable events = %d, want 1", n)
	}
	if n := len(h.events("task_blocked")); n != 0 {
		t.Fatalf("task_blocked events = %d, want 0", n)
	}
	// The renderStatus assertions (the status names the stop and
	// `kalfa run --run-id provider-test`) are in internal/cli's
	// TestProviderUnavailableStatus: internal/cli imports this package.

	resumed := providerHarness(t, repo, clock, providerOverrides{
		makeInvoker: claudeWorker(func(opts agents.InvokeOptions, _ string) types.AgentRun { return writeChange(t, repo)(opts) }),
	})
	if done := resumed.run(t).Counts[state.TaskDone]; done != 2 {
		t.Fatalf("done = %d, want 2", done)
	}
	if s := resumed.store.Run().StoppedEarly; s != nil {
		t.Fatalf("stoppedEarly = %q, want absent", *s)
	}
	if n := len(resumed.store.Task("T1").Attempts); n != 1 {
		t.Fatalf("T1 attempts = %d, want 1", n)
	}
}

func TestProviderRetriesWithinOneAttemptUsingTheFullBackoffCadence(t *testing.T) {
	t.Parallel()
	repo := newProviderRepo(t)
	clock := newProviderClock(t)
	calls := 0
	h := providerHarness(t, repo, clock, providerOverrides{
		makeInvoker: claudeWorker(func(opts agents.InvokeOptions, _ string) types.AgentRun {
			calls++
			if calls <= 6 {
				return providerError(t, "API Error: 503 Service Unavailable")
			}
			return writeChange(t, repo)(opts)
		}),
	})
	if got := providerConfig(t, nil, false).Policy.ProviderWaitMinutes; got != 180 {
		t.Fatalf("provider_wait_minutes default = %v, want 180", got)
	}
	if done := h.run(t).Counts[state.TaskDone]; done != 2 {
		t.Fatalf("done = %d, want 2", done)
	}
	if calls != 8 {
		t.Fatalf("calls = %d, want 8", calls)
	}
	expectWaits(t, clock, minutes(1, 2, 5, 10, 15, 15))
	attempts := h.store.Task("T1").Attempts
	if len(attempts) != 1 || attempts[0].Attempt != 1 || attempts[0].Outcome != state.OutcomePassed {
		t.Fatalf("T1 attempts = %+v, want [{attempt 1 passed}]", attempts)
	}
	journalled := []int64{}
	for _, e := range h.events("provider_wait") {
		ms, _ := e["waitMs"].(float64)
		journalled = append(journalled, int64(ms))
	}
	if !reflect.DeepEqual(journalled, clock.waits) {
		t.Fatalf("journalled waits = %v, want %v", journalled, clock.waits)
	}
}

func TestProviderStopsAtTheWaitLimitWithoutConsumingAnAttempt(t *testing.T) {
	t.Parallel()
	repo := newProviderRepo(t)
	clock := newProviderClock(t)
	calls := 0
	cfg := providerConfig(t, waitFor(2), false)
	h := providerHarness(t, repo, clock, providerOverrides{
		config: &cfg,
		makeInvoker: claudeWorker(func(agents.InvokeOptions, string) types.AgentRun {
			calls++
			return providerError(t, "network error: read ECONNRESET")
		}),
	})
	summary := h.run(t)
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	expectWaits(t, clock, []int64{minute, minute})
	expectStopped(t, summary, "provider unavailable: claude: network error: read ECONNRESET")
	expectCounts(t, summary.Counts, map[state.TaskStatus]int{
		state.TaskPending: 2, state.TaskBlocked: 0, state.TaskSkipped: 0, state.TaskRunning: 0,
	})
	if n := len(h.store.Task("T1").Attempts); n != 0 {
		t.Fatalf("T1 attempts = %d, want 0", n)
	}
}

// codexFailureHarness is codexFailureHarness of the test file: a fake codex
// that prints error events, a turn.failed with the last error, and stderr,
// and exits 1; the run uses the real invoker.
func codexFailureHarness(t *testing.T, repo string, clock *providerClock, waitMinutes float64, errors []string, stderr string) providerRun {
	t.Helper()
	lines := []string{}
	for _, message := range errors[:len(errors)-1] {
		lines = append(lines, jsonLine(t, struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}{"error", message}))
	}
	type failure struct {
		Message string `json:"message"`
	}
	lines = append(lines, jsonLine(t, struct {
		Type  string  `json:"type"`
		Error failure `json:"error"`
	}{"turn.failed", failure{errors[len(errors)-1]}}))
	fakeProvider(t, "codex", strings.Join(lines, "\n")+"\n", stderr, 1)
	cfg := parseRaw(t, map[string]any{
		"gates": []any{}, "agents": map[string]any{"builder": map[string]any{"provider": "codex"}},
		"policy": map[string]any{"review": false, "provider_wait_minutes": waitMinutes},
	})
	return providerHarness(t, repo, clock, providerOverrides{config: &cfg})
}

// expectFirstWait checks the first provider_wait event's message and waitMs.
func expectFirstWait(t *testing.T, h providerRun, message string, waitMs int64) {
	t.Helper()
	waits := h.events("provider_wait")
	if len(waits) == 0 {
		t.Fatal("no provider_wait event")
	}
	if waits[0]["message"] != message || waits[0]["waitMs"] != float64(waitMs) {
		t.Fatalf("provider_wait = %v, want message %q and waitMs %d", waits[0], message, waitMs)
	}
}

// Sequential, subtests included: codexFailureHarness scripts the fake codex
// through t.Setenv (PATH and the fake-CLI variables), and one subtest swaps
// time.Local. Both change the whole process.
func TestProviderCodexFailures(t *testing.T) {
	t.Run("uses the Codex usage-limit reset and stop reason after a reconnect event", func(t *testing.T) {
		repo := newProviderRepo(t)
		clock := newProviderClock(t)
		message := "Usage limit reached. Resets at 2026-12-05T16:04:00Z."
		h := codexFailureHarness(t, repo, clock, 3, []string{"Reconnecting...", message + "\nMore detail"}, "")

		summary := h.run(t)

		expectWaits(t, clock, minutes(3))
		expectStopped(t, summary, "provider unavailable: codex: "+message)
		if n := len(h.events("provider_wait")); n != 1 {
			t.Fatalf("provider_wait events = %d, want 1", n)
		}
		expectFirstWait(t, h, message, 3*minute)
	})

	t.Run("stops without sleeping when Codex stderr has a fatal error and JSONL has a rate limit", func(t *testing.T) {
		repo := newProviderRepo(t)
		clock := newProviderClock(t)
		h := codexFailureHarness(t, repo, clock, 2, []string{"Rate limit reached"}, "Invalid API key")

		summary := h.run(t)

		expectWaits(t, clock, []int64{})
		expectStopped(t, summary, "provider unavailable: codex: Invalid API key")
	})

	t.Run("reports the fatal stderr line, not an unrelated line before it, when JSONL has a rate limit", func(t *testing.T) {
		repo := newProviderRepo(t)
		clock := newProviderClock(t)
		h := codexFailureHarness(t, repo, clock, 2, []string{"Rate limit reached"}, "Reconnecting...\nInvalid API key")

		summary := h.run(t)

		expectWaits(t, clock, []int64{})
		expectStopped(t, summary, "provider unavailable: codex: Invalid API key")
	})

	t.Run("keeps the reset hint that follows a matching Codex stderr line", func(t *testing.T) {
		repo := newProviderRepo(t)
		clock := newProviderClock(t)
		h := codexFailureHarness(t, repo, clock, 3, []string{"Reconnecting..."},
			"Reconnecting...\nUsage limit reached.\nResets at 2026-12-05T16:04:00Z.")

		summary := h.run(t)

		expectWaits(t, clock, minutes(3))
		expectStopped(t, summary, "provider unavailable: codex: Usage limit reached.")
		if n := len(h.events("provider_wait")); n != 1 {
			t.Fatalf("provider_wait events = %d, want 1", n)
		}
		expectFirstWait(t, h, "Usage limit reached.", 3*minute)
	})

	t.Run("reports a Codex stderr status diagnostic that wraps across lines, not the line before it", func(t *testing.T) {
		repo := newProviderRepo(t)
		clock := newProviderClock(t)
		h := codexFailureHarness(t, repo, clock, 3, []string{"Reconnecting..."}, "Reconnecting...\nHTTP error\n503\nRetry after 2 minutes")

		summary := h.run(t)

		expectStopped(t, summary, "provider unavailable: codex: HTTP error")
		// The retry hint on a later line still sets the first wait.
		expectFirstWait(t, h, "HTTP error", 2*minute)
	})

	t.Run("reports a bare Codex stderr status line and its retry hint before a later HTTP error summary", func(t *testing.T) {
		repo := newProviderRepo(t)
		clock := newProviderClock(t)
		h := codexFailureHarness(t, repo, clock, 3, []string{"Reconnecting..."},
			"Reconnecting...\n503 Service Unavailable\nRetry after 2 minutes\nHTTP error 503")

		summary := h.run(t)

		expectStopped(t, summary, "provider unavailable: codex: 503 Service Unavailable")
		expectFirstWait(t, h, "503 Service Unavailable", 2*minute)
	})

	t.Run("schedules a zone-less Codex ISO reset in the runner local zone", func(t *testing.T) {
		// vi.stubEnv('TZ', ...) in the TypeScript; Go reads the zone once at
		// start, so the test swaps time.Local instead.
		loc, err := time.LoadLocation("America/Los_Angeles")
		if err != nil {
			t.Fatal(err)
		}
		saved := time.Local
		time.Local = loc
		t.Cleanup(func() { time.Local = saved })
		repo := newProviderRepo(t)
		clock := newProviderClock(t)
		h := codexFailureHarness(t, repo, clock, 4, []string{"Usage limit reached. Resets at 2026-12-05T08:04:00"}, "")

		h.run(t)

		expectWaits(t, clock, minutes(4))
		waits := h.events("provider_wait")
		if len(waits) != 1 || waits[0]["waitMs"] != float64(4*minute) || waits[0]["retryAt"] != "2026-12-05T16:04:00.000Z" {
			t.Fatalf("provider_wait events = %v", waits)
		}
	})
}

func TestProviderHonoursResetWithinTheCap(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		reset   string
		minutes int64
		resumes bool
	}{
		{"2026-12-05T16:04:00Z", 4, true},
		{"8:04am (America/Los_Angeles)", 4, true},
		{"2026-12-05T17:00:00Z", 10, false},
	} {
		t.Run("honours reset at "+c.reset+" within the cap", func(t *testing.T) {
			t.Parallel()
			repo := newProviderRepo(t)
			clock := newProviderClock(t)
			calls := 0
			cfg := providerConfig(t, waitFor(10), false)
			h := providerHarness(t, repo, clock, providerOverrides{
				config: &cfg,
				makeInvoker: claudeWorker(func(opts agents.InvokeOptions, _ string) types.AgentRun {
					calls++
					if calls == 1 {
						return providerError(t, "You've hit your usage limit · resets "+c.reset)
					}
					return writeChange(t, repo)(opts)
				}),
			})
			summary := h.run(t)
			expectWaits(t, clock, minutes(c.minutes))
			wantCalls, wantDone := 1, 0
			if c.resumes {
				wantCalls, wantDone = 3, 2
			}
			if calls != wantCalls {
				t.Fatalf("calls = %d, want %d", calls, wantCalls)
			}
			if done := summary.Counts[state.TaskDone]; done != wantDone {
				t.Fatalf("done = %d, want %d", done, wantDone)
			}
			if !c.resumes && !regexp.MustCompile(`^provider unavailable: claude:`).MatchString(summary.StoppedEarly) {
				t.Fatalf("stoppedEarly = %q", summary.StoppedEarly)
			}
		})
	}
}

func TestProviderParksABuilderDiffAndRetainsItsSpendWhenReviewCannotStart(t *testing.T) {
	t.Parallel()
	repo := newProviderRepo(t)
	clock := newProviderClock(t)
	cfg := providerConfig(t, nil, true)
	builder := &worker{provider: "claude", build: func(opts agents.InvokeOptions, _ string) types.AgentRun {
		run := writeChange(t, repo)(opts)
		run.CostUsd = 0.1
		return run
	}}
	reviewer := &worker{provider: "codex", build: func(agents.InvokeOptions, string) types.AgentRun {
		return providerError(t, "Invalid API key")
	}}
	h := providerHarness(t, repo, clock, providerOverrides{
		config: &cfg,
		makeInvoker: func(role string) agents.Invoker {
			if role == "builder" {
				return builder
			}
			return reviewer
		},
	})
	summary := h.run(t)
	expectStopped(t, summary, "provider unavailable: codex: Invalid API key")
	t1 := h.store.Task("T1")
	if t1.Status != state.TaskPending || len(t1.Attempts) != 0 || t1.CostUsd != 0.1 {
		t.Fatalf("T1 = status %q, %d attempts, cost %v; want pending, 0, 0.1", t1.Status, len(t1.Attempts), t1.CostUsd)
	}
	if t1.StashRef == nil || *t1.StashRef == "" {
		t.Fatal("T1 has no stashRef")
	}
	if status := gitIn(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("git status = %q, want clean", status)
	}
}

// The run the TypeScript runner left interrupted (docs/GOPORT.md G3): a
// state file it wrote, resumed by the Go runner in place.
func TestProviderLoadsAndResumesTheInterruptedStateFixture(t *testing.T) {
	t.Parallel()
	repo := newProviderRepo(t)
	clock := newProviderClock(t)
	fixture, err := filepath.Abs(filepath.Join("..", "..", "testdata", "fixtures", "state", "interrupted-run.state.json"))
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := state.ReadStateFile(fixture)
	if err != nil || loaded == nil {
		t.Fatalf("readStateFile = %v, %v", loaded, err)
	}
	record := loaded.Record
	dir, err := state.EnsureStateDir(repo, state.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(jsonLine(t, record)), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureR2, ok := record.Tasks.Get("R2")
	if !ok {
		t.Fatal("fixture has no R2")
	}
	wantR2 := jsonLine(t, fixtureR2)

	fixturePlan := parsePlan(t, map[string]any{
		"version": 1, "goal": "Resume fixture",
		"tasks": []any{task("R1", "R1"), task("R2", "R2"), task("R5", "R5")},
	})
	calls := 0
	h := providerHarness(t, repo, clock, providerOverrides{
		runID: record.RunID, plan: &fixturePlan,
		makeInvoker: claudeWorker(func(opts agents.InvokeOptions, _ string) types.AgentRun {
			calls++
			return writeChange(t, repo)(opts)
		}),
	})
	if done := h.run(t).Counts[state.TaskDone]; done != 3 {
		t.Fatalf("done = %d, want 3", done)
	}
	if calls != 2 {
		t.Fatalf("builder calls = %d, want 2", calls)
	}
	if got := jsonLine(t, h.store.Task("R2")); got != wantR2 {
		t.Fatalf("R2 after the run =\n%s\nwant the fixture's\n%s", got, wantR2)
	}
}
