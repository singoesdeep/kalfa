# 0294. `kalfa run` keeps stopping gracefully on the first SIGTERM

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
Review finding 20261209-233834 T8 (`internal/cli/run.go:250`) notes that the Go `run`
treats SIGTERM like Ctrl-C: the first stops the run after the current step and a
second exits 130. In the TypeScript, `program.ts:706-708` registers only
`process.once('SIGINT', onSignal)`. SIGTERM is unhandled there, so Node dies at once:
exit status 143 on POSIX, no lock release, no notification.

Task T6's acceptance criterion reads: "SIGTERM handling matches src/cli (first stops
gracefully, as the TypeScript does)". That holds for `kalfa auto` (`auto.ts:97-98`
registers the same handler for SIGINT and SIGTERM) and for `kalfa panel`
(`program.ts:841-842`). It does not hold for `kalfa run`, so the criterion and the
`run` source disagree. Nothing under `tests/` or in the `kalfa stop` documentation
(`templates.ts:410`) pins an exit code or output for a run that receives SIGTERM.
`kalfa stop` sends SIGTERM and follows it with SIGKILL after 5 seconds, so the run
ends either way.

## Decision
Keep ADR 0259's behaviour for `kalfa run`:
- The first relayed SIGTERM prints the stopping line and cancels the runner.
- A second relayed signal of either kind releases the lock and exits 130 through
  `exitProcess`.

This follows the acceptance criterion and the CLI's other long-running commands
(`auto`, `panel`). It does not follow `program.ts`'s SIGINT-only `run`.
`TestRunSIGTERMStopsGracefully` in `internal/cli/run_test.go` sends
`syscall.SIGTERM` through `env.NotifySignals` and asserts both steps. It runs on
every platform because it goes through the seam, not a real signal. ADR 0259 stays
in force; this record confirms its SIGTERM consequence as deliberate.

## Consequences
- A supervisor or `kalfa stop` that sends SIGTERM to a Go run gets the stopping line
  and a clean stop at the next step boundary (or SIGKILL from `kalfa stop` after 5
  seconds), instead of exit 143.
- The run's own exit code replaces 143. A script that checks for 143 sees something
  else.
- Between the first SIGTERM and `kalfa stop`'s SIGKILL 5 seconds later, a run whose
  current step ends in time goes through `runAction`'s normal way out:
  - it releases the lock;
  - it fires the terminal notification (usually `blocked`, since the interrupted
    tasks are left unfinished);
  - it prints its summary and the resume command.
  `kalfa stop` also journals `run_stopped`, so such a stop can leave both
  records. A run still inside its step when SIGKILL lands does none of this, as
  in the TypeScript.
- The stopping line says "press Ctrl-C again to kill" even when SIGTERM caused it.
- If a later decision wants exact parity with `program.ts`, `runAction` can register
  for `os.Interrupt` only. Go's default SIGTERM handling would then kill the process,
  and this record and the test would change together.

## Alternatives considered
- **Die at once on SIGTERM (`exitProcess(143)` without releasing the lock).** This
  matches `program.ts` byte for byte. It contradicts the task's acceptance
  criterion, and it leaves a stale lock that the next run or `kalfa stop` has to
  reclaim.
- **Relay only `os.Interrupt` in `run`.** This gives the same parity as the previous
  option, with the same objection.
