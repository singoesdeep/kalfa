# 0167. A Go gate run settles through `exec.Cmd.WaitDelay`, counts a context done at settle as an abort, and decodes each stream incrementally

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
`runShell` in `src/gates/gates.ts` is built on Node's event model: `close`
settles, `exit` starts a `STDIO_DRAIN_MS` drain timer, `setEncoding('utf8')`
gives each stream a decoder flushed at `end`, and the abort listener sets
`cancelled` synchronously inside `abort()`, before any later event. Go has
none of these events, and `context.Context` replaces `AbortSignal`, so the
Go port has to choose how each maps. Two of the choices change observable
results: a cancellation from inside `OnOutput` runs its `context.AfterFunc`
callback on another goroutine and can lose the race with `Wait` returning,
which would pass a gate the TypeScript fails; and the TypeScript leaves
open how invalid UTF-8 is replaced, beyond "whatever V8 does".

## Decision
- `internal/gates.runShell` uses `process.ShellCommand` with
  `cmd.Stdout`/`cmd.Stderr` set to its own `io.Writer`s (not
  `StdoutPipe`) and `cmd.WaitDelay = process.StdioDrain`: `cmd.Wait`
  returns when the pipes end (the `close` path) or, once the process has
  exited, after the drain, having closed the pipes and waited for its
  copiers. Its error does not tell the two apart (`exec.ErrWaitDelay` only
  on exit 0), and nothing relies on it. Not `exec.CommandContext`, whose
  cancel kills only the shell.
- The timeout is a `time.AfterFunc`, the abort a `context.AfterFunc`; each
  sets its flag under the run's mutex, unless already settled, before
  calling `process.KillTree(p, {Descendants, Fallback})` outside the mutex.
  A context already done after `Start` is handled inline, at once.
- At settle, under the same mutex, `settled` is set and **`ctx.Err() != nil`
  also sets `cancelled`**: a cancel that happened before settling counts
  whether or not its callback has run, which is what the synchronous
  listener gives the TypeScript.
- Every chunk is appended to the merged output and handed to the sinks and
  `OnOutput` under the mutex, so the merged order equals callback order and
  nothing is delivered after settling.
- Each stream has a decoder that holds back a valid but unfinished trailing
  sequence and replaces each maximal invalid subpart with one U+FFFD (the
  WHATWG/V8 rule). What it holds back is flushed after `cmd.Wait` returns,
  on both paths: no write can follow it.
- The exit code comes from `cmd.ProcessState.ExitCode()`; a negative one
  (killed by a signal) is "no code", reported as `-1`.

## Consequences
- The drain bound and the `exit`-then-drain behaviour follow from the
  standard library; nothing else owns the pipes.
- On the drain path Node destroys the streams without flushing, so a
  trailing incomplete sequence is dropped there, while Go emits one U+FFFD
  for it. Only output that stops mid-character while a survivor holds the
  pipes shows the difference.
- Callers' `OnOutput` and sink functions run on exec's copying goroutines,
  with the run's mutex held: they must not block for long or call back into
  the gate.
- A context cancelled after `Wait` returned but before the settle lock is
  taken still fails the gate; the TypeScript has the same window between
  `exit`/`close` and `finish`.

## Alternatives considered
- **`StdoutPipe` and own drain timer.** Would allow a per-stream flush at
  EOF, but duplicates what `WaitDelay` does and must avoid calling `Wait`
  before reads finish. Rejected for the cost of one edge case.
- **Rely on the `context.AfterFunc` callback alone.** Racy: the
  `exits 0 after the abort` tests would flake.
- **`strings.ToValidUTF8` per chunk, as ADR 0165 does for git.** Collapses
  runs of invalid bytes into one U+FFFD and cannot hold back a split
  character, which is the bug SPEC R4 fixed.
