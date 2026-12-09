# 0244. `RunDoctor` returns only the config load's unexpected error, and its guards turn returned errors into `check errored` entries

- **Status:** accepted
- **Task:** T16
- **Reversal cost:** moderate

## Context
`runDoctor` in `src/doctor/doctor.ts` says it "never throws". In practice it
can throw in one place. The config check is an unguarded IIFE that rethrows
anything that is not a `ConfigError`. Every other check runs inside
`guard`/`guardMany`, which catch any exception and turn it into
`{ status: 'fail', detail: 'check errored: <message>' }`. Go has no
exceptions. The helpers the checks call (`git.StatusEntries`,
`runner.IsInside`, `state.ReadStateFile`, `config.LoadPlan`, the probe seam
from ADR 0242) return errors instead, and the task fixed the signature as
`RunDoctor(ctx, opts) (DoctorReport, error)`. Two things were left open: what
the error return means, and whether a guard should also recover panics.
The TypeScript runs the two CLI probes with `Promise.all`, so they run
concurrently, but the report order must not depend on which finishes first.

## Decision
- `RunDoctor` returns a non-nil error in exactly one case: `config.LoadConfig`
  fails with an error that is not a `*config.ConfigError`. That is the one
  throw that escapes the TypeScript. A `*ConfigError` becomes the `config`
  fail check, as in the TypeScript.
- Every guarded check is a `func() (Check, error)` or a
  `func() ([]Check, error)`. `guard` and `guardMany` turn a returned error into
  `check errored: ` + `err.Error()`. Each error is classified at the point
  where the TypeScript has its own `catch`:
  - In git-clean, a `*git.GitError` gives a fail whose detail is its message.
  - In git-commits, a `HeadSha`/`CurrentBranch` error gives `ok` with detail `""`.
  - In isolation, any `WorktreeList` error gives the "`git worktree` does not
    work here" fail.
  - In state, a `*state.StateError` gives the bespoke fail.
  - In plan, a `*config.ConfigError` gives the plan fail.
  
  Every other error goes to the guard.
- A probe error, which is the seam's rejection, makes that CLI's check
  `check errored: <err>`, as `safeProbe` plus `guard` does.
- Guards do not `recover()` panics. A panic in Go is a programming error,
  not a failure mode the TypeScript's `catch` was written for.
- Both probes always run, each in its own goroutine. Each writes to a fixed
  slot, and `RunDoctor` waits for both. `ctx` is passed to the probe, and
  `ProbeCli` honours it as described in ADR 0243. The report is assembled
  afterwards in the TypeScript's fixed order.

## Consequences
The CLI port can treat `RunDoctor`'s error as the TypeScript's uncaught
exception, which prints and exits 1. A panic inside a check, for example a
nil dereference, crashes doctor instead of becoming a `check errored`
line. The TypeScript would have reported it and kept going. A cancelled
`ctx` does not stop the git and file checks, which are quick and
synchronous. It only makes the probes report that they were cancelled.
ADR 0242 deferred the byte shape of `kalfa doctor --json`, and it is still
open. The task that ports the CLI owns it, and it can rely on `RunDoctor`
always returning a non-nil `Checks`.

## Alternatives considered
- Recovering panics in `guard`. This matches "never throws" more literally,
  but it hides bugs and makes stack traces useless. Rejected.
- Never returning an error and turning the config's unexpected error into a
  check. That would silently change what the TypeScript does. Rejected.
