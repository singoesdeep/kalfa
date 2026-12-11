# 0203. `ProviderWait` is safe for concurrent calls: a mutex, a check-and-set stop, and a shutdown context derived from the run's

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
`src/runner/provider-wait.ts` relies on JavaScript's single thread: `waiting`
and `stopped` are plain fields, and between the moment one call decides to
stop and the moment it sets `stopped` nothing else can run. Its shutdown
`AbortController` is aborted from the user's signal only while a call is
waiting. Go callers can invoke wrapped invokers from several goroutines, and a
Go API has to say what a nil clock, redactor, reporter or run context means.
The TypeScript also does its time arithmetic in doubles: with a fractional
`provider_wait_minutes` (the config accepts any number), the deadline and the
remaining time can carry a fraction of a millisecond.

## Decision
- `waiting` and `stopped` are guarded by a mutex. It is never held across the
  inner `Invoke`, `report` or `Sleep`.
- The stop is a check-and-set under the mutex. A call that finds the wait
  already stopped by another call returns that stored error (no `Provider`, no
  `Failure`) and does not report or stop again. The call that stops returns a
  separate `*ProviderPaused` carrying `Provider` and a copy of the failure with
  its message redacted to the first line.
- `Check` returns an untyped `nil` before a stop and the stored
  `*ProviderPaused` after it.
- The shutdown context is `context.WithCancel(runCtx)`, cancelled when the wait
  stops. Every path that would sleep checks `runCtx` first, so this matches the
  TypeScript's listener that is attached only during a wait. A nil `runCtx` is
  `context.Background()`.
- A sleep error is returned unless the shutdown context is done.
- The deadline, the remaining time and their comparisons are float64
  milliseconds, as in the TypeScript. `WaitMs` (and the time `RetryAt` is
  built from) is that value truncated to an integer, which is what a timer and
  `new Date(...)` would have done with it.
- A nil clock func means the real clock; a nil `report` reports nowhere; a nil
  redactor is `state.NewRedactor(nil, nil)`, which masks the built-in patterns
  only. The TypeScript requires a redactor, so the last two are Go-only
  defaults no TypeScript caller relies on.

## Consequences
- The runner can run tasks in parallel through one `ProviderWait` without
  extra locking.
- A `provider_wait` event's `WaitMs` can be up to a millisecond below the
  TypeScript's fractional value when the minutes are fractional; integer
  minutes give identical numbers.
- Which of two racing calls gets the error with `Provider` and `Failure` is
  decided by the scheduler; the other sees the plain stop, as it would if it
  had checked a moment later.

## Alternatives considered
- **No locking, single-goroutine use documented:** matches the TypeScript, but
  parallel tasks would race on `waiting` and `stopped`.
- **Overwriting `stopped` unconditionally**, as the TypeScript does: under Go
  concurrency two calls could both report `provider_unavailable`. Rejected.
- **Integer milliseconds throughout:** simpler, but rounding the deadline
  changes when a fractional limit expires.
