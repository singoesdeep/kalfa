# 0213. `RequestRevision` returns a flat `RequestResult`, `ReplanAfterBlock` returns `(ReplanOutcome, error)`, and the runner keeps the first error of the host's callbacks

- **Status:** superseded by 0292
- **Task:** T11
- **Reversal cost:** moderate

## Context
This task ports `requestRevision`, `ReplanHost` and `replanAfterBlock` from
`src/plan/replan.ts` into `internal/planning` (ADR 0204), and `Runner.replan`
into `internal/runner`. Several TypeScript shapes have no direct Go form:

- `RequestResult` and `ReplanOutcome` are an object with optional members and
  a discriminated union.
- `replanAfterBlock` throws on any git, store, journal or file failure. ADR
  0211 says the Go runner returns errors where the TypeScript throws.
- The task fixes the host's callbacks as `Adopt func(plan.Plan)` and
  `CommitBookkeeping func(string)`, with no error result. The runner's
  `refreshBoard` and `commitBookkeeping` do return errors, and in the
  TypeScript a throw from either one ends the run.
- `requestRevision` tells an undefined `repair` apart from an empty one
  (`repair ?? 'unknown'`), and the `replan_try` journal event leaves out
  `errors` when it is undefined.
- The runner's `handled` set was a Go map. The TypeScript spreads a `Set` in
  insertion order into `settled`, and that list goes into the planner's
  prompt.

## Decision
- `RequestRevision(ctx, planner agents.Invoker, input, RequestOptions)
  RequestResult`. `ctx` is the signal (nil is none). `RequestResult` has
  `Paused`, `PlannerUnavailable`, `Revision *Revision` (nil when absent),
  `Error` ("" when absent), `Tries`, `CostUsd` and `CostKnown`. In
  `RequestOptions`, a `MaxTries` of 0 means 3. `OnTry(attempt, errors
  *string)` gets nil on the first try. Inside the loop, `repair` is a
  `*string`, so a planner error of `""` is kept apart from no repair at all.
  `ProviderPaused` is detected with `errors.As`. `costKnown` is cleared only
  when `CostKnown` is non-nil and false, as `run.costKnown === false` is.
- `ReplanOutcome` is a struct with `Kind` (`ReplanRevised`, `ReplanFailed` or
  `ReplanSkipped`), `Plan`, `Record state.ReplanRecord` and `Reason`.
- `ReplanAfterBlock(ctx, host) (ReplanOutcome, error)`. Wherever the
  TypeScript would throw (git, state, journal, revision files, plan file),
  it returns the error at once. `Runner.replan` returns that error, and
  `runInOrder` returns it, so the run ends there, as a throw does.
- `ReplanHost` keeps the callback signatures the task gives. The runner's
  closures record the first error that `refreshBoard` (in `Adopt`) or
  `commitBookkeeping` returns. Once an error is recorded, `CommitBookkeeping`
  commits nothing. `Runner.replan` returns the error once
  `ReplanAfterBlock` has returned.
- A failed `ReplanRecord` gets `Changes: []`, never nil. A revised one gets
  non-nil `Changes`, `Retired` and `Warnings`. This makes `state.json` and
  the journal write `[]` where the TypeScript writes `[]`.
- In the journal `plan_revised` event, `summary` is always written, as `""`
  when the planner gave none, because the TypeScript schema defaults it to
  `''`. The runner `Event` leaves it out when it is empty, as the TypeScript
  spread does.
- `runInOrder` keeps its handled ids in a `handledSet`: a membership map plus
  a slice in insertion order. `settled` is built from that slice.
- `state.RunDir` is called with `state.StateDir` explicitly. Its `stateDir`
  argument has no default.

## Consequences
- `ReplanAfterBlock` itself cannot see a callback's failure. After `Adopt`
  fails, the runner's `CommitBookkeeping` closure does nothing, as the
  TypeScript throw never reaches the commit. The error is returned once
  `ReplanAfterBlock` has returned, and the run ends with it.
- In `RequestOptions`, an explicit `maxTries: 0` (no tries at all) cannot be
  expressed. No caller passes it.
- Callers have to check the error as well as `Kind`.
- Code that later needs `handled` (parallel lanes) uses the `handledSet`
  type, not a map.

## Alternatives considered
- **Give `Adopt` and `CommitBookkeeping` error results.** This is more
  idiomatic, and an error would stop the replan at the same point as the
  TypeScript throw. It was rejected because the task fixes these signatures.
- **Panic in the callbacks and recover in the runner.** Rejected for the same
  reason as in ADR 0211.
- **A sum type (an interface with three variants) for `ReplanOutcome`.**
  Rejected. It adds type switches at the single call site, and the
  TypeScript's three variants only ever add fields.
- **`repair` as a plain string, with `""` meaning absent.** Rejected. A
  planner whose `error` is `""` would then print `unknown` in the final
  message, and `errors` would be missing from its `replan_try` event. The
  TypeScript prints and journals the empty string. The pointer costs little
  and keeps the port literal.
