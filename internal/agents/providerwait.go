package agents

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// This file ports src/runner/provider-wait.ts. It lives in internal/agents,
// not internal/runner, because replanning (internal/planning) needs
// ProviderPaused and internal/runner imports internal/planning. See ADR 0202.

const providerMinuteMs = 60_000

var providerBackoffMinutes = []int64{1, 2, 5, 10, 15}

// ProviderClock is the clock ProviderWait reads and sleeps on. A nil func
// means the real clock.
type ProviderClock struct {
	// Now returns milliseconds since the epoch.
	Now func() int64
	// Sleep waits ms milliseconds, or returns ctx's error once ctx is done.
	Sleep func(ctx context.Context, ms int64) error
}

func (c ProviderClock) now() int64 {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now().UnixMilli()
}

func (c ProviderClock) sleep(ctx context.Context, ms int64) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, ms)
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// The ProviderEvent types.
const (
	ProviderWaitEvent        = "provider_wait"
	ProviderUnavailableEvent = "provider_unavailable"
)

// ProviderEvent is what ProviderWait reports. A provider_wait event has
// Message, WaitMs and, when the wait ends before the deadline, RetryAt; a
// provider_unavailable event has Reason.
type ProviderEvent struct {
	Type     string
	Provider string
	TaskID   string
	Message  string
	WaitMs   int64
	// RetryAt is an ISO time, or "" when absent.
	RetryAt string
	Reason  string
}

// ProviderPaused stops the run: a provider stayed unavailable, or the user
// aborted during a wait.
//
// Provider and Failure are set only on the error returned by the call whose
// provider gave up: which provider, and its failure with the message redacted
// to its first line. A caller that names its own role in the report (the
// replan planner, ADR 0151) reads them; the stop reason stays
// `provider unavailable: ...`.
type ProviderPaused struct {
	Message  string
	Provider string
	Failure  *types.ProviderFailure
}

func (e *ProviderPaused) Error() string { return e.Message }

// ProviderWait waits out a provider that is temporarily unavailable, with a
// backoff, up to a time limit fixed at the first failure, and then stops
// every wrapped invoker. See ADR 0203.
type ProviderWait struct {
	minutes  float64
	report   func(ProviderEvent)
	redactor *state.Redactor
	clock    ProviderClock
	runCtx   context.Context
	shutdown context.Context
	stop     context.CancelFunc

	mu      sync.Mutex
	waiting int
	stopped *ProviderPaused
}

// NewProviderWait builds a ProviderWait. A nil runCtx means the user cannot
// abort; cancelling runCtx during a wait stops it with 'aborted by user'.
func NewProviderWait(minutes float64, report func(ProviderEvent), redactor *state.Redactor, clock ProviderClock, runCtx context.Context) *ProviderWait {
	if runCtx == nil {
		runCtx = context.Background()
	}
	if redactor == nil {
		redactor = state.NewRedactor(nil, nil)
	}
	if report == nil {
		report = func(ProviderEvent) {}
	}
	// The TypeScript aborts its shutdown controller from runCtx's abort only
	// while a call waits; every path that would sleep checks runCtx first, so
	// deriving it from runCtx behaves the same.
	shutdown, stop := context.WithCancel(runCtx)
	return &ProviderWait{
		minutes: minutes, report: report, redactor: redactor, clock: clock,
		runCtx: runCtx, shutdown: shutdown, stop: stop,
	}
}

// IsWaiting reports whether any call is waiting out a provider.
func (w *ProviderWait) IsWaiting() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.waiting > 0
}

// Reason is the stop reason, or "" if the wait has not stopped.
func (w *ProviderWait) Reason() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped == nil {
		return ""
	}
	return w.stopped.Message
}

// Check returns the stop error once the wait has stopped, and nil before.
func (w *ProviderWait) Check() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped == nil {
		return nil
	}
	return w.stopped
}

// Wrap returns an Invoker that waits out agent's transient provider
// failures. charge is called with every run that failed on the provider.
func (w *ProviderWait) Wrap(agent Invoker, taskID string, charge func(types.AgentRun)) Invoker {
	return &waitingInvoker{wait: w, agent: agent, taskID: taskID, charge: charge}
}

type waitingInvoker struct {
	wait   *ProviderWait
	agent  Invoker
	taskID string
	charge func(types.AgentRun)
}

func (i *waitingInvoker) Provider() string { return i.agent.Provider() }
func (i *waitingInvoker) Label() string    { return i.agent.Label() }

func (i *waitingInvoker) Invoke(ctx context.Context, prompt string, opts InvokeOptions) (types.AgentRun, error) {
	return i.wait.invoke(ctx, i.agent, i.taskID, prompt, opts, i.charge)
}

func (w *ProviderWait) userAborted() bool { return w.runCtx.Err() != nil }

func (w *ProviderWait) invoke(ctx context.Context, agent Invoker, taskID, prompt string, opts InvokeOptions, charge func(types.AgentRun)) (types.AgentRun, error) {
	var deadline float64
	hasDeadline := false
	var budget *float64
	if opts.MaxBudgetUsd != nil {
		b := *opts.MaxBudgetUsd
		budget = &b
	}
	provider := agent.Provider()

	for retry := 0; ; retry++ {
		if err := w.Check(); err != nil {
			return types.AgentRun{}, err
		}
		callOpts := opts
		if budget != nil {
			b := *budget
			callOpts.MaxBudgetUsd = &b
		}
		run, err := agent.Invoke(ctx, prompt, callOpts)
		if err != nil {
			return run, err
		}
		failure := run.ProviderFailure
		if failure == nil {
			return run, nil
		}
		if charge != nil {
			charge(run)
		}
		if err := w.Check(); err != nil {
			return types.AgentRun{}, err
		}
		if w.userAborted() {
			return types.AgentRun{}, &ProviderPaused{Message: "aborted by user"}
		}
		if budget != nil {
			*budget -= run.CostUsd
		}

		now := w.clock.now()
		if !hasDeadline {
			deadline = float64(now) + w.minutes*providerMinuteMs
			hasDeadline = true
		}
		remaining := deadline - float64(now)
		message := FirstLine(w.redactor.Redact(failure.Message).Text)
		if failure.Kind == types.ProviderTransient && remaining > 0 && (budget == nil || *budget > 0) {
			backoff := providerBackoffMinutes[min(retry, len(providerBackoffMinutes)-1)] * providerMinuteMs
			delay := backoff
			if resetAt, ok := ProviderResetAt(failure.Message, time.UnixMilli(now)); ok && resetAt.UnixMilli() > now {
				delay = resetAt.UnixMilli() - now
			}
			// The TypeScript keeps a fractional remaining time; a timer and
			// an ISO time both drop the fraction, so WaitMs is truncated.
			waitMs := int64(math.Min(float64(delay), remaining))
			canRetry := float64(delay) <= remaining
			event := ProviderEvent{Type: ProviderWaitEvent, Provider: provider, TaskID: taskID, Message: message, WaitMs: waitMs}
			if canRetry {
				event.RetryAt = jsstr.ISOString(time.UnixMilli(now + waitMs))
			}
			if err := w.sleep(event, waitMs); err != nil {
				return types.AgentRun{}, err
			}
			if err := w.Check(); err != nil {
				return types.AgentRun{}, err
			}
			if w.userAborted() {
				return types.AgentRun{}, &ProviderPaused{Message: "aborted by user"}
			}
			if canRetry && float64(w.clock.now()) <= deadline {
				continue
			}
		}

		reason := ProviderUnavailablePrefix + provider + ": " + message
		// Check and set in one step: a call that loses the race to stop sees
		// the stop as having happened first, as Check would have shown it.
		w.mu.Lock()
		if prior := w.stopped; prior != nil {
			w.mu.Unlock()
			return types.AgentRun{}, prior
		}
		w.stopped = &ProviderPaused{Message: reason}
		w.mu.Unlock()
		w.report(ProviderEvent{Type: ProviderUnavailableEvent, Provider: provider, TaskID: taskID, Reason: reason})
		w.stop()
		return types.AgentRun{}, &ProviderPaused{
			Message:  reason,
			Provider: provider,
			Failure:  &types.ProviderFailure{Kind: failure.Kind, Message: message},
		}
	}
}

// sleep reports the wait and sleeps on the shutdown context. An error from
// the clock is returned unless the shutdown caused it.
func (w *ProviderWait) sleep(event ProviderEvent, waitMs int64) error {
	w.mu.Lock()
	w.waiting++
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.waiting--
		w.mu.Unlock()
	}()
	w.report(event)
	if err := w.clock.sleep(w.shutdown, waitMs); err != nil && w.shutdown.Err() == nil {
		return err
	}
	return nil
}
