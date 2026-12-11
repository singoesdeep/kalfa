# 0287. A gate whose shell the Windows fallback killed reports no exit code, through an `OnFallbackKill` hook on `KillTreeOptions`

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
Review finding 20261208-172111 T3. On Windows, when `taskkill` cannot
start or exits nonzero, `killTree` falls back to killing the gate's shell
itself (ADR 0020). In the TypeScript that is `child.kill('SIGKILL')`:
libuv records the signal, Node settles with `code === null`, and
`runGate` reports `exitCode: res.code ?? -1`, so `-1`. Go's
`Process.Kill` calls `TerminateProcess` with exit code 1, and
`ProcessState.ExitCode()` returns 1. ADR 0167's rule, "a negative exit code
is no code", never sees the kill on Windows, so the Go gate reported
`exitCode: 1`.

The exit code alone cannot tell the two cases apart: a shell that exits 1
by itself looks the same. Only the code that called `Kill` knows that it
did. That code is `process.KillTree`, which runs the fallback on a
goroutine after `taskkill` exits, while `runShell` settles on its own
goroutine when `cmd.Wait` returns.

## Decision
- `process.KillTreeOptions` gets `OnFallbackKill func(kill func() bool)`.
  It is Windows only and used only with `Fallback`. When it is set, the
  fallback calls it instead of calling `Kill` directly. The hook calls
  `kill` at most once. `kill` reports whether `Kill` succeeded. It fails
  for a child that has already exited, which matches Node's guard
  (`child.exitCode === null && child.signalCode === null`).
- `runShell` in `internal/gates` passes a hook that takes `run.mu`,
  returns if the run has settled, and otherwise records
  `run.signalled = kill()`. The lock is held across the kill, and the
  settle after `cmd.Wait` reads the result under the same lock. A `Wait`
  that returns as soon as the kill lands therefore cannot build the result
  before `signalled` is set.
- When `signalled` is set, the result carries no code, and `RunGate`
  reports `-1` as before.
- This record supersedes the exit-code bullet of ADR 0167 ("a negative one
  (killed by a signal) is no code"): no code now means either a negative
  `ExitCode()` or a fallback kill. The rest of ADR 0167 stands, and so does
  ADR 0020's fallback.
- `TestRunGateOnWindowsWhenTaskkillFails` asserts `ExitCode == -1` in both
  of its cases.

## Consequences
- The gate result matches the TypeScript on this path. A successful
  `taskkill /T /F` still gives exit code 1, as it does in Node: there the
  process is killed from outside and Node sees a plain exit.
- The hook is opt-in. The agent runner does not pass `Fallback`, and
  doctor, notify and the panel jobs pass `Fallback` without the hook, so
  their behaviour is unchanged. If one of them reports a child's exit
  code, it has the same divergence. It would need its own hook, which
  this task did not add (see the task report).
- The hook runs on `KillTree`'s goroutine while holding the caller's lock.
  It must not wait on anything that needs that lock. `Kill` does not.

## Alternatives considered
- **Make `KillTree` return whether it killed the child.** Rejected: on the
  `taskkill`-exits-nonzero path the fallback happens later, on a
  goroutine, after `KillTree` has returned.
- **A plain callback after a successful `Kill`.** Rejected: `cmd.Wait` can
  return between `Kill` and the callback, and the result would then be
  built without the flag. That race is the reason the hook wraps the
  kill instead.
- **Report exit code 1 and record the divergence.** Rejected: the task
  asks for the TypeScript's `-1`, and `-1` is how a reader tells that the
  gate was killed apart from one that failed.
