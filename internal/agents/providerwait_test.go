package agents

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// No TypeScript unit test covers src/runner/provider-wait.ts; these are
// derived from its code.

var waitStart = time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC).UnixMilli()

// fakeClock advances now by each sleep and records the sleeps.
type fakeClock struct {
	mu     sync.Mutex
	now    int64
	sleeps []int64
	// onSleep, when set, replaces advancing the clock.
	onSleep func(ctx context.Context, ms int64) error
}

func (c *fakeClock) clock() ProviderClock {
	return ProviderClock{
		Now: func() int64 {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.now
		},
		Sleep: func(ctx context.Context, ms int64) error {
			c.mu.Lock()
			c.sleeps = append(c.sleeps, ms)
			c.mu.Unlock()
			if c.onSleep != nil {
				return c.onSleep(ctx, ms)
			}
			c.mu.Lock()
			c.now += ms
			c.mu.Unlock()
			return nil
		},
	}
}

// scriptedAgent answers each call with the next run, and the last one after.
type scriptedAgent struct {
	runs    []types.AgentRun
	calls   int
	budgets []*float64
}

func (a *scriptedAgent) Provider() string { return "claude" }
func (a *scriptedAgent) Label() string    { return "claude:opus" }
func (a *scriptedAgent) Invoke(_ context.Context, _ string, opts InvokeOptions) (types.AgentRun, error) {
	a.budgets = append(a.budgets, opts.MaxBudgetUsd)
	run := a.runs[min(a.calls, len(a.runs)-1)]
	a.calls++
	return run, nil
}

func failedRun(t *testing.T, message, kind string, cost float64) types.AgentRun {
	t.Helper()
	failure := ClassifyProviderFailure(message)
	if failure == nil || failure.Kind != kind {
		t.Fatalf("ClassifyProviderFailure(%q) = %+v, want kind %s", message, failure, kind)
	}
	return types.AgentRun{ProviderFailure: failure, CostUsd: cost}
}

func minutes(ms ...int64) []int64 {
	out := make([]int64, len(ms))
	for i, m := range ms {
		out[i] = m * 60_000
	}
	return out
}

func equalInts(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type recorder struct {
	mu     sync.Mutex
	events []ProviderEvent
}

func (r *recorder) report(e ProviderEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func TestProviderWait(t *testing.T) {
	redactor := state.NewRedactor(nil, nil)

	t.Run("backs off 1, 2, 5, 10, 15, 15 minutes and then succeeds", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		fail := failedRun(t, "API Error: 503 Service Unavailable", types.ProviderTransient, 0)
		agent := &scriptedAgent{runs: []types.AgentRun{fail, fail, fail, fail, fail, fail, {Ok: true, Text: "done"}}}
		rec := &recorder{}
		wait := NewProviderWait(180, rec.report, redactor, clock.clock(), context.Background())
		charged := 0
		run, err := wait.Wrap(agent, "T1", func(types.AgentRun) { charged++ }).Invoke(context.Background(), "p", InvokeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if run.Text != "done" || agent.calls != 7 {
			t.Fatalf("run = %+v, calls = %d", run, agent.calls)
		}
		if want := minutes(1, 2, 5, 10, 15, 15); !equalInts(clock.sleeps, want) {
			t.Fatalf("sleeps = %v, want %v", clock.sleeps, want)
		}
		if charged != 6 {
			t.Fatalf("charged %d times, want 6", charged)
		}
		if len(rec.events) != 6 {
			t.Fatalf("events = %+v", rec.events)
		}
		first := rec.events[0]
		if first.Type != "provider_wait" || first.Provider != "claude" || first.TaskID != "T1" ||
			first.WaitMs != 60_000 || first.RetryAt != "2026-12-04T00:01:00.000Z" ||
			first.Message != "API Error: 503 Service Unavailable" {
			t.Fatalf("first event = %+v", first)
		}
		if wait.Reason() != "" || wait.Check() != nil || wait.IsWaiting() {
			t.Fatal("the wait stopped after a success")
		}
	})

	t.Run("stops once the wait limit runs out", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		agent := &scriptedAgent{runs: []types.AgentRun{failedRun(t, "fetch failed: ECONNRESET", types.ProviderTransient, 0)}}
		rec := &recorder{}
		wait := NewProviderWait(2, rec.report, redactor, clock.clock(), context.Background())
		_, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
		var paused *ProviderPaused
		if !errors.As(err, &paused) {
			t.Fatalf("err = %v", err)
		}
		if agent.calls != 2 {
			t.Fatalf("calls = %d, want 2", agent.calls)
		}
		if want := minutes(1, 1); !equalInts(clock.sleeps, want) {
			t.Fatalf("sleeps = %v, want %v", clock.sleeps, want)
		}
		if !strings.HasPrefix(paused.Message, "provider unavailable: ") ||
			paused.Message != "provider unavailable: claude: fetch failed: ECONNRESET" {
			t.Fatalf("reason = %q", paused.Message)
		}
		if paused.Provider != "claude" || paused.Failure == nil || paused.Failure.Kind != types.ProviderTransient ||
			paused.Failure.Message != "fetch failed: ECONNRESET" {
			t.Fatalf("paused = %+v", paused)
		}
		if len(rec.events) != 3 || rec.events[1].Type != "provider_wait" || rec.events[2].Type != "provider_unavailable" ||
			rec.events[2].Reason != paused.Message {
			t.Fatalf("events = %+v", rec.events)
		}
		// The second wait would end past the deadline: it has no retry time.
		if rec.events[0].RetryAt == "" || rec.events[1].RetryAt != "" || rec.events[1].WaitMs != 60_000 {
			t.Fatalf("events = %+v", rec.events)
		}
		if wait.Reason() != paused.Message {
			t.Fatalf("Reason() = %q", wait.Reason())
		}
	})

	t.Run("does not sleep on a failure that is not transient", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		agent := &scriptedAgent{runs: []types.AgentRun{failedRun(t, "Invalid API key · Please run /login", types.ProviderFatal, 0)}}
		wait := NewProviderWait(180, nil, redactor, clock.clock(), context.Background())
		_, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
		var paused *ProviderPaused
		if !errors.As(err, &paused) || !strings.HasPrefix(paused.Message, "provider unavailable: claude: ") {
			t.Fatalf("err = %v", err)
		}
		if len(clock.sleeps) != 0 || agent.calls != 1 {
			t.Fatalf("sleeps = %v, calls = %d", clock.sleeps, agent.calls)
		}
	})

	t.Run("waits until the reset time a hint names", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		agent := &scriptedAgent{runs: []types.AgentRun{
			{ProviderFailure: &types.ProviderFailure{Kind: types.ProviderTransient, Message: "usage limit · resets 2026-12-04T00:30:00Z"}},
			{Ok: true},
		}}
		rec := &recorder{}
		wait := NewProviderWait(180, rec.report, redactor, clock.clock(), context.Background())
		if _, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{}); err != nil {
			t.Fatal(err)
		}
		if want := minutes(30); !equalInts(clock.sleeps, want) {
			t.Fatalf("sleeps = %v, want %v", clock.sleeps, want)
		}
		if rec.events[0].RetryAt != "2026-12-04T00:30:00.000Z" {
			t.Fatalf("event = %+v", rec.events[0])
		}
	})

	t.Run("leaves out the retry time when the delay exceeds the remaining time", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		agent := &scriptedAgent{runs: []types.AgentRun{
			{ProviderFailure: &types.ProviderFailure{Kind: types.ProviderTransient, Message: "usage limit · resets 2026-12-04T05:00:00Z"}},
		}}
		rec := &recorder{}
		wait := NewProviderWait(60, rec.report, redactor, clock.clock(), context.Background())
		_, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
		var paused *ProviderPaused
		if !errors.As(err, &paused) {
			t.Fatalf("err = %v", err)
		}
		if len(rec.events) != 2 || rec.events[0].RetryAt != "" || rec.events[0].WaitMs != 60*60_000 {
			t.Fatalf("events = %+v", rec.events)
		}
		if agent.calls != 1 {
			t.Fatalf("calls = %d", agent.calls)
		}
	})

	t.Run("gives aborted by user when the run is cancelled during a wait", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		runCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var wait *ProviderWait
		clock.onSleep = func(ctx context.Context, _ int64) error {
			if !wait.IsWaiting() {
				t.Error("not waiting during the sleep")
			}
			cancel()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
				return errors.New("the sleep was not interrupted")
			}
		}
		agent := &scriptedAgent{runs: []types.AgentRun{failedRun(t, "API Error: 503 Service Unavailable", types.ProviderTransient, 0)}}
		rec := &recorder{}
		wait = NewProviderWait(180, rec.report, redactor, clock.clock(), runCtx)
		_, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
		var paused *ProviderPaused
		if !errors.As(err, &paused) || paused.Message != "aborted by user" || paused.Failure != nil {
			t.Fatalf("err = %v", err)
		}
		if wait.IsWaiting() || agent.calls != 1 || wait.Reason() != "" {
			t.Fatalf("waiting = %v, calls = %d, reason = %q", wait.IsWaiting(), agent.calls, wait.Reason())
		}
		if len(rec.events) != 1 {
			t.Fatalf("events = %+v", rec.events)
		}
	})

	t.Run("passes the next call a budget reduced by the charged cost", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		fail := failedRun(t, "API Error: 503 Service Unavailable", types.ProviderTransient, 0.25)
		agent := &scriptedAgent{runs: []types.AgentRun{fail, fail, {Ok: true}}}
		wait := NewProviderWait(180, nil, redactor, clock.clock(), context.Background())
		budget := 1.0
		if _, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{MaxBudgetUsd: &budget}); err != nil {
			t.Fatal(err)
		}
		var got []float64
		for _, b := range agent.budgets {
			if b == nil {
				t.Fatal("a call got no budget")
			}
			got = append(got, *b)
		}
		if len(got) != 3 || got[0] != 1 || got[1] != 0.75 || got[2] != 0.5 {
			t.Fatalf("budgets = %v", got)
		}
		if budget != 1 {
			t.Fatalf("the caller's budget changed to %v", budget)
		}
	})

	t.Run("stops without waiting when the budget is spent", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		agent := &scriptedAgent{runs: []types.AgentRun{failedRun(t, "API Error: 503 Service Unavailable", types.ProviderTransient, 1)}}
		wait := NewProviderWait(180, nil, redactor, clock.clock(), context.Background())
		budget := 1.0
		_, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{MaxBudgetUsd: &budget})
		var paused *ProviderPaused
		if !errors.As(err, &paused) || len(clock.sleeps) != 0 {
			t.Fatalf("err = %v, sleeps = %v", err, clock.sleeps)
		}
	})

	t.Run("check after a stop returns the same reason", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		agent := &scriptedAgent{runs: []types.AgentRun{failedRun(t, "Invalid API key · Please run /login", types.ProviderFatal, 0)}}
		wait := NewProviderWait(180, nil, redactor, clock.clock(), context.Background())
		if wait.Check() != nil {
			t.Fatal("Check before a stop returned an error")
		}
		wrapped := wait.Wrap(agent, "T1", func(types.AgentRun) {})
		_, err := wrapped.Invoke(context.Background(), "p", InvokeOptions{})
		var paused *ProviderPaused
		if !errors.As(err, &paused) {
			t.Fatalf("err = %v", err)
		}
		var checked *ProviderPaused
		if !errors.As(wait.Check(), &checked) || checked.Message != paused.Message || checked.Provider != "" || checked.Failure != nil {
			t.Fatalf("Check() = %+v", checked)
		}
		// Every later call stops before invoking the agent.
		other := &scriptedAgent{runs: []types.AgentRun{{Ok: true}}}
		_, err = wait.Wrap(other, "T2", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
		if !errors.As(err, &checked) || checked.Message != paused.Message || other.calls != 0 {
			t.Fatalf("err = %v, calls = %d", err, other.calls)
		}
	})

	t.Run("charges once per failed run", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		fail := failedRun(t, "API Error: 503 Service Unavailable", types.ProviderTransient, 0.1)
		agent := &scriptedAgent{runs: []types.AgentRun{fail, fail, fail, {Ok: true, CostUsd: 0.2}}}
		wait := NewProviderWait(180, nil, redactor, clock.clock(), context.Background())
		var charged []types.AgentRun
		if _, err := wait.Wrap(agent, "T1", func(run types.AgentRun) { charged = append(charged, run) }).Invoke(context.Background(), "p", InvokeOptions{}); err != nil {
			t.Fatal(err)
		}
		if len(charged) != 3 {
			t.Fatalf("charged %d times, want 3", len(charged))
		}
		for _, run := range charged {
			if run.ProviderFailure == nil {
				t.Fatalf("charged a run without a failure: %+v", run)
			}
		}
	})

	t.Run("keeps the label and provider of the wrapped agent", func(t *testing.T) {
		wait := NewProviderWait(180, nil, redactor, ProviderClock{}, nil)
		wrapped := wait.Wrap(&scriptedAgent{}, "T1", nil)
		if wrapped.Label() != "claude:opus" || wrapped.Provider() != "claude" {
			t.Fatalf("label = %q, provider = %q", wrapped.Label(), wrapped.Provider())
		}
	})

	t.Run("returns a sleep error the shutdown did not cause", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		boom := errors.New("boom")
		clock.onSleep = func(context.Context, int64) error { return boom }
		agent := &scriptedAgent{runs: []types.AgentRun{failedRun(t, "API Error: 503 Service Unavailable", types.ProviderTransient, 0)}}
		wait := NewProviderWait(180, nil, redactor, clock.clock(), context.Background())
		_, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("redacts the message and keeps its first line", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		agent := &scriptedAgent{runs: []types.AgentRun{{ProviderFailure: &types.ProviderFailure{
			Kind: types.ProviderFatal, Message: "  bad key sk-abcdefghijklmnop1234\nsecond line",
		}}}}
		wait := NewProviderWait(180, nil, redactor, clock.clock(), context.Background())
		_, err := wait.Wrap(agent, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
		var paused *ProviderPaused
		if !errors.As(err, &paused) || paused.Failure == nil {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(paused.Message, "sk-abcdefghijklmnop1234") || strings.Contains(paused.Message, "second line") ||
			!strings.HasPrefix(paused.Message, "provider unavailable: claude: bad key ") ||
			paused.Failure.Message != strings.TrimPrefix(paused.Message, "provider unavailable: claude: ") {
			t.Fatalf("paused = %+v", paused)
		}
	})

	t.Run("a stop wakes a call waiting on another task", func(t *testing.T) {
		clock := &fakeClock{now: waitStart}
		sleeping := make(chan struct{})
		clock.onSleep = func(ctx context.Context, _ int64) error {
			close(sleeping)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
				return errors.New("the sleep was not interrupted")
			}
		}
		wait := NewProviderWait(180, nil, redactor, clock.clock(), context.Background())
		waiter := &scriptedAgent{runs: []types.AgentRun{failedRun(t, "API Error: 503 Service Unavailable", types.ProviderTransient, 0)}}
		done := make(chan error, 1)
		go func() {
			_, err := wait.Wrap(waiter, "T1", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
			done <- err
		}()
		<-sleeping
		fatal := &scriptedAgent{runs: []types.AgentRun{failedRun(t, "Invalid API key · Please run /login", types.ProviderFatal, 0)}}
		_, stopErr := wait.Wrap(fatal, "T2", func(types.AgentRun) {}).Invoke(context.Background(), "p", InvokeOptions{})
		var stopped, woken *ProviderPaused
		if !errors.As(stopErr, &stopped) || stopped.Failure == nil {
			t.Fatalf("stop err = %v", stopErr)
		}
		if err := <-done; !errors.As(err, &woken) || woken.Message != stopped.Message || woken.Failure != nil {
			t.Fatalf("woken err = %v", err)
		}
		if waiter.calls != 1 {
			t.Fatalf("waiter calls = %d", waiter.calls)
		}
	})
}
