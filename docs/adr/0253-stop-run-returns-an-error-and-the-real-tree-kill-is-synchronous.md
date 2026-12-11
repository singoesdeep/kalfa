# 0253. `StopRun` returns `(int, error)`, and the real tree kill is a synchronous executor separate from `process.KillTree`

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
The task asks for the exit code to be `stopRun(...)`'s result. But the
TypeScript's `stopRun` can also reject: `new Journal(...)` and
`requestAutoStop` throw when the state directory or a file cannot be
written. Go needs somewhere to put that.

`internal/process.KillTree` already kills trees for gates and agents. It
starts `taskkill` without waiting for it and returns nothing, and on POSIX
sends only SIGKILL. `kalfa stop` has to report every failure (ADR 0007) and
wait a grace period between SIGTERM and SIGKILL (ADR 0006).

Some details have no single Go spelling: the TypeScript's optional fields
and its `null` exit status.

## Decision
- `StopRun(Options) (int, error)`. The int is the TypeScript's exit code. An
  error is returned only where the TypeScript throws: the journal or the
  autopilot stop request could not be written. `kalfa stop` returns that
  error to `cli.Run`, which prints `kalfa: <err>` and exits 1 (ADR 0248). A
  non-zero code becomes `*ExitError{Code}`.
- `Options.TreeKill` is required, and there is no fallback to the system
  killer. `IsAlive`, `Now` and `Sleep` default to the real check, the clock
  and `time.Sleep`. A zero `ConfirmAttempts` means 10 and a zero
  `ConfirmIntervalMs` means 200, following Go's zero-value defaults (as ADR
  0237 does for `now`). The TypeScript would read an explicit `0` as one
  attempt with no wait; no caller passes 0.
- `SystemTreeKill(goos, graceMs, Inject)` runs `ExecuteKillPlan` with
  `RealEffects`:
  - `exec` runs the command to completion and captures stderr, with the
    window hidden on Windows. A start failure is `ExecResult.Error`, carrying
    Go's text (as in ADR 0163). A command ended by a signal has a nil
    `Status` and reports `exited with status null`.
  - `signal` is `syscall.Kill` on POSIX. ESRCH means the process is gone.
    EPERM and EINVAL are worded as Node words them (`kill EPERM`); any other
    error keeps Go's text.
  - It does not reuse `process.KillTree`.
- A lock that cannot be removed reports Go's `os.Remove` error text inside
  the TypeScript's fixed sentence.

## Consequences
- Tests inject the tree kill, the effects, the process listing, the clock
  and sleep. No test executes a plan for real or signals a process.
- There are two tree killers in the code base. `process.KillTree` is
  fire-and-forget for timeouts; `stop.SystemTreeKill` is synchronous and
  reports what failed. A fix to one does not reach the other.
- Error texts from Go's runtime are exempt from byte parity, as in ADR 0158.

## Alternatives considered
- **`StopRun` returns only an int and maps a write failure to 1.** Rejected:
  it would hide the reason, where the TypeScript prints it.
- **Reuse `process.KillTree`.** Rejected: it cannot report failures and has
  no grace period.
- **Pointer options for `ConfirmAttempts`.** Rejected as noise for a seam
  only tests use.
