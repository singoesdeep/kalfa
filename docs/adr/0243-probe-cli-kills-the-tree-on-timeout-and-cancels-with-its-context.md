# 0243. `ProbeCli` kills the probe's process tree on timeout, honours its context, and decodes output once

- **Status:** accepted
- **Task:** T15
- **Reversal cost:** trivial

## Context
`probeCli` calls `child.kill('SIGKILL')` after 10 s. On Windows the child is
the `cmd.exe` that `shell: true` starts, so the real CLI survives and keeps
the pipes open. Node's `close` would then wait for it indefinitely. The
port's ground rules say Windows process trees are killed as a tree, and
ADR 0219 does this for the notify hook. The Go signature
`ProbeCli(ctx, binary)` adds a context, and the TypeScript has no
counterpart for one. The TypeScript also decodes each stdout and stderr
chunk on its own.

## Decision
- On timeout, `ProbeCli` calls `process.KillTree(cmd.Process,
  KillTreeOptions{Fallback: true})`. On Windows that kills the whole tree
  with taskkill, falling back to the shell. On POSIX there is no shell, so
  only the binary is killed, as in the TypeScript. `cmd.WaitDelay =
  process.StdioDrain` bounds the wait for anything that still holds a pipe,
  and `exec.ErrWaitDelay` counts as a normal exit. The result is unchanged:
  `{found: true, error: "timed out after 10000ms"}`.
- If `ctx` is cancelled first, the probe is killed the same way and returns
  `{Found: true, Error: "probe cancelled: " + ctx.Err()}`. This is new text
  with no TypeScript source. It only appears when the caller cancels.
- If `Start` fails (missing binary, NUL byte, anything else), the result is
  `ProbeResult{}`, i.e. `{found: false}`. A `Wait` error other than an exit
  status or the drain gives the same result.
- A process ended by a signal reports `exited null`, as Node's close code
  does.
- stdout and stderr are each decoded once, after exit. A multibyte character
  split across reads is not turned into U+FFFD the way per-chunk
  `toString('utf8')` can do it.

## Consequences
On Windows, a hung CLI's grandchildren are gone when doctor returns, where
the TypeScript would leave them running or wait on them. The cancellation
text is not covered by parity, and a future `kalfa doctor` that wires
Ctrl-C to the context has to accept it.

## Alternatives considered
- Kill only the child, exactly as the TypeScript does. Rejected: on Windows
  `Wait` would rely on the drain alone, and an orphaned CLI would be left
  running.
- Ignore the context. Rejected: a caller that cancels would still wait up
  to 10 s.
