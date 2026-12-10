# 0292. `RequestRevision` returns `OnTry`'s error and stops the revision loop at once

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
In `src/plan/replan.ts`, `replanAfterBlock` passes
`onTry: (attempt, errors) => journal.event('replan_try', …)` to
`requestRevision`. `journal.event` throws when the append fails. The throw
escapes `requestRevision` before `planner.invoke` runs, so no later try is
made and nothing more is spent.

In the Go port, `RequestOptions.OnTry` returned nothing. `ReplanAfterBlock`
kept the first journal error in a closure variable and checked it only after
`RequestRevision` returned. When the `replan_try` write failed, the loop kept
invoking the planner up to `MaxTries` (three paid planner calls) before the
error surfaced. The run still ended with the error, but it paid for planner
calls the TypeScript never makes.

Go has no throw. The port had to choose how `OnTry` reports a failure to the
loop.

This record replaces ADR 0213, which fixed
`RequestRevision(…) RequestResult` and an `OnTry` that returns nothing. Only
that part changes. The rest of 0213 still holds as written: the
`RequestResult` fields, `repair` as a `*string`, `ReplanOutcome`,
`ReplanAfterBlock(ctx, host) (ReplanOutcome, error)` returning at once where
the TypeScript throws, and the runner keeping the first error of the host's
callbacks.

## Decision
- `RequestOptions.OnTry` is `func(attempt int, errs *string) error`.
- `RequestRevision` returns `(RequestResult, error)`. A non-nil error from
  `OnTry` is returned at once with a zero `RequestResult`, before the
  planner is invoked for that attempt. This error is the only one
  `RequestRevision` returns. Every other way the loop ends (abort, provider
  pause, start failure, invalid revisions) stays in `RequestResult`, as
  before.
- `ReplanAfterBlock`'s `OnTry` returns `j.Event("replan_try", …)`.
  `ReplanAfterBlock` returns that error unchanged, before `SetRunMeta` or any
  other bookkeeping, as the TypeScript does when the throw unwinds it.

`TestReplanAfterBlockStopsWhenTheReplanTryWriteFails` turns the journal
file into a directory after `replan_start` is written. It checks that
`ReplanAfterBlock` returns an error and that the planner is never asked.

## Consequences
- A failed `replan_try` write costs nothing more than the TypeScript's does.
- Every caller of `RequestRevision` must handle a second return value. The
  callers today are `ReplanAfterBlock` and `request_test.go`.
- When `OnTry` fails, the cost of earlier tries in the same call is not
  returned, because the `RequestResult` is zero. This matches the
  TypeScript, where the throw discards the partial result too. A future
  caller that needs that spend would have to add it to the error path.

## Alternatives considered
- **Keep the closure variable and check it inside the loop through a
  second callback, or a "stop" field on `RequestOptions`:** this works but
  spreads one throw across two hooks, and a caller can forget the check.
- **Put the error in a new `RequestResult.Err` field:** this mixes a
  caller-side I/O failure with the planner outcomes the struct describes,
  and a caller that reads only `Error` would silently treat it as a failed
  revision.
- **Panic in `OnTry` and recover in `ReplanAfterBlock`:** this is closest to
  a throw, but it is not idiomatic Go and it hides the control flow.
