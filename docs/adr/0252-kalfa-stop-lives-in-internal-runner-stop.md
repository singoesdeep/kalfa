# 0252. `kalfa stop` lives in its own package, `internal/runner/stop`, not in `internal/runner`

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** moderate

## Context
`src/runner/stop.ts` imports the autopilot's stop request and
acknowledgement API from `src/auto/stop.ts`, which the Go port already has
in `internal/auto`. But `internal/auto/autopilot.go` imports
`internal/runner`, so a `stop.go` inside `internal/runner` that imports
`internal/auto` is an import cycle. ADR 0163 said the kill plans would be
ported "in `internal/runner`"; that was written before the autopilot port
made the cycle real.

## Decision
- The port of `src/runner/stop.ts` is package `stop` at
  `internal/runner/stop`. It imports `internal/auto`, `internal/state`,
  `internal/journal`, `internal/process` and `internal/jsstr`, and nothing
  imports it but `internal/cli`.
- This refines ADR 0163: the process-table helpers stay in
  `internal/process`, and `stop.ParseProcessTable` and `stop.DescendantsOf`
  are one-line forwards to them, not copies. The plans, the executor,
  `SystemTreeKill` and `StopRun` live in `internal/runner/stop` rather than
  in `internal/runner`.
- The exported names are `KillStep`, `DefaultGraceMs`, `WindowsKillPlan`,
  `PosixKillPlan`, `TreeKillPlan` (taking a `runtime.GOOS` value, with
  `"windows"` for TypeScript's `'win32'`), `TreeKill`, `ExecResult`,
  `KillEffects`, `TreeKillError`, `ExecuteKillPlan`, `RealEffects`,
  `SystemTreeKill`, `Options` and `StopRun`.

## Consequences
- No cycle, and `internal/auto` stays free to import the runner.
- The directory nests under `runner` to mirror `src/runner/stop.ts`, but it is
  a separate package: nothing unexported in `internal/runner` is reachable
  from it, and it must not grow imports of `internal/runner` that
  `internal/auto` would then reach.
- Readers following ADR 0163 to `internal/runner` for the kill plans find
  them one directory down.

## Alternatives considered
- **Put stop in `internal/runner` and inject the auto functions.** Rejected:
  every caller would have to wire three functions and two constants that
  have exactly one implementation.
- **Move the stop request API out of `internal/auto` into `internal/state`.**
  Rejected: it is outside this task's scope and would churn an already-ported
  package and its tests.
- **A top-level `internal/stop`.** Equivalent; the nested path keeps the
  mapping to `src/runner/stop.ts` obvious.
