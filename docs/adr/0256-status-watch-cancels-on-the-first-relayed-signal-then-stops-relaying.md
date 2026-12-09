# 0256. `kalfa status --watch` cancels its watch on the first relayed signal, then stops relaying

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
`program.ts` uses `process.once('SIGINT', () => controller.abort())`. The
first Ctrl-C aborts the watch, which then returns exit 1 at the top of its
next tick. A second Ctrl-C gets Node's default handling and kills the
process. SIGTERM is not handled, so Node dies from it.

The Go CLI receives signals only through `env.NotifySignals`. This is the
first command that uses it. By default it relays both `os.Interrupt` and
SIGTERM, and a Go process that relays a signal is not killed by it.

## Decision
`statusWatch` creates a channel and registers it with `env.NotifySignals`.
A goroutine waits for the first signal on that channel or for the end of
the watch:
- On a signal of any kind, it calls the `stop` function, so later signals
  get the runtime's default handling again, and then cancels the watch
  context.
- The command always calls `stop` when it returns.

`watchRun` returns `nothingToWatch` (exit 1) once the context is done and
writes nothing more. This matches what an aborted TypeScript watch prints.
The real sleep wakes as soon as the context is cancelled. It does not wait
out the interval.

The interval is `Math.max(100, Number(ms) || 1000)`, used as `setTimeout`
uses a delay: a fraction is truncated, and a delay above 2^31-1 ms becomes
1 ms, as Node overflows it. `--interval 1e10` therefore polls every
millisecond in both ports. This is kept as is, with a `// TODO(port):`.

## Consequences
Ctrl-C behaves as it does in the TypeScript: the first ends the watch with
exit 1, and a second during shutdown kills the process.

SIGTERM differs. The TypeScript dies from the signal itself: no further
output, and on POSIX an exit status of 143. The Go watch ends cleanly with
exit 1. A supervisor that checks for 143 will see 1.

## Alternatives considered
- Cancel on `os.Interrupt` only and ignore other relayed signals: SIGTERM
  would then neither stop the watcher nor kill it.
- Re-raise SIGTERM after `stop`: there is no portable way to do this
  (Windows), and it adds process-level side effects to a function the tests
  call in-process.
