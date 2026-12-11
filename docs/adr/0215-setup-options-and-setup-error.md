# 0215. `Options.Setup` and `Options.SetupTimeoutMs`, with zero as the 30-minute default, and `*SetupError` as a returned error

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
`RunnerOptions` has `setup?: string[]` and `setupTimeoutMs?: number`, and
`runSetup` uses `this.opts.setupTimeoutMs ?? 30 * 60 * 1000`. A failed setup
throws `SetupError`, a subclass of `Error` named `SetupError`, which callers
(the CLI and the tests) detect with `instanceof`. Go has no `undefined` for
an `int` and no exceptions.

## Decision
- `Options.Setup []string` and `Options.SetupTimeoutMs int`. A nil or empty
  `Setup` skips setup. A `SetupTimeoutMs` of 0 means the 30-minute default,
  following the port's convention that a zero value is the TypeScript's
  absent value (ADR 0180).
- `type SetupError struct{ Message string }` with
  `Error() string { return e.Message }`. `Message` is the failure plus the
  remedy, as the TypeScript `SetupError` message is. `Run` returns it as a
  `*SetupError`, and callers detect it with `errors.As`. The journal's
  `setup_failed` event carries the failure without the remedy, as in the
  TypeScript.
- `runSetup` runs before the ADR index refresh, with each command as a gate
  named `setup-<n>` (`required`, `max_output_chars` 4000). When
  `Options.Artifacts` is set, its streams go to
  `.kalfa/runs/<run-id>/setup/setup-<n>.std{out,err}.log` through `RunSink`.

## Consequences
- `SetupTimeoutMs: 0` cannot mean "no time to run". That was never a usable
  setting.
- A caller that wraps the error must keep it reachable through `errors.As`.

## Alternatives considered
- **`SetupTimeoutMs *int`.** Rejected. It is an extra pointer for a value
  whose zero has no meaning of its own, as `SpawnInfo.Pid` already treats 0
  as absent. A pointer stays the right choice where zero is meaningful, as
  for `InvokeOptions.MaxBudgetUsd`.
- **A sentinel `ErrSetup` wrapped with `fmt.Errorf`.** Rejected. The task
  asks for an exported error type with a `Message` field, matching
  `WorkspaceError`.
