# 0259. `kalfa run` handles signals through `env.NotifySignals` and exits 130 through a replaceable seam

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
`program.ts` uses `process.once('SIGINT', onSignal)`. The first Ctrl-C
prints `\n\nstopping after the current step — press Ctrl-C again to kill\n`
and aborts the runner. It also registers a second `once` handler that
calls `process.exit(130)`. `process.exit` still fires the `'exit'`
listener, so the lock is released. SIGTERM is not handled, and Node dies
from it.

The Go CLI receives signals only through `env.NotifySignals`. By default
this relays both `os.Interrupt` and SIGTERM (see ADR 0256). Tests call
`cli.Run` in-process, so they cannot let `os.Exit` run.

## Decision
- `runAction` registers a buffered channel with `env.NotifySignals` after
  setup and before the run starts. A goroutine waits for a signal of any
  relayed kind:
  - **First signal:** writes the stopping line to stdout, then cancels the
    runner's context.
  - **Second signal:** releases the lock, then calls the package variable
    `exitProcess(130)`.
- `exitProcess` is `os.Exit` in production. Only tests replace it.
- When `runAction` returns, the goroutine stops and the relay is stopped.
- Every write `run` makes to stdout or stderr goes through one mutex. The
  renderer, the signal goroutine and the prose therefore never interleave
  mid-write.

## Consequences
- Ctrl-C behaves as in the TypeScript: once to stop gracefully, twice to
  exit 130 with the lock released.
- SIGTERM differs. It is relayed, so it also stops the run gracefully, where
  Node would die at once. A supervisor that sends SIGTERM gets a clean,
  resumable stop and the run's own exit code instead of 143. This is the
  same trade-off ADR 0256 made for `status --watch`.
- A test that drives the exit-130 path must restore `exitProcess`. After the
  fake exit returns, `runAction` keeps going to its normal end. The real
  exit never returns.

## Alternatives considered
- **React to `os.Interrupt` only.** SIGTERM would then neither stop nor kill
  the run, because a relayed signal is swallowed.
- **Call `os.Exit` directly.** No test could drive the second-signal path.
