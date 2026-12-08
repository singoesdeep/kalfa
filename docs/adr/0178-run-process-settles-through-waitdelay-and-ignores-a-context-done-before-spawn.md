# 0178. `RunProcess` settles through `exec.Cmd.WaitDelay`, kills on a later cancel, and leaves a process whose context was done before it started running

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
`runProcess` in `src/agents/provider.ts` is built on Node's event model:
`close` settles, `exit` starts a `STDIO_DRAIN_MS` drain, `setEncoding('utf8')`
decodes each stream incrementally, `onSpawn` runs right after `spawn()` even
when the spawn then fails, and the abort listener is added with
`signal.addEventListener('abort', …)`. A listener added to a signal that is
already aborted never fires, and unlike `runShell` in `src/gates/gates.ts`
(which checks `signal.aborted` after adding its listener) `runProcess` does
not check: a process spawned under an already-aborted signal is not killed
and runs to its end or its timeout. Go has none of these events, and the
port has to say how each maps, including whether to keep that gap.

## Decision
- `RunProcess` mirrors `internal/gates.runShell` (ADR 0167): its own
  `io.Writer`s for stdout and stderr, `cmd.Stdin = strings.NewReader(input)`
  (exec ignores EPIPE on that copy), `cmd.WaitDelay = process.StdioDrain`,
  a `time.AfterFunc` for the timeout that sets `TimedOut` before calling
  `process.KillTree(p, KillTreeOptions{})`, and a `context.AfterFunc` for the
  abort. Not `exec.CommandContext`.
- Each decoded chunk is recorded, timestamped (`LastOutputAt`), handed to
  `OnOutput` and split for `OnLine` under one mutex, so callbacks never run
  concurrently and none run after settling. An empty decoded chunk produces
  no callback, as Node emits no `data` event for it. After `cmd.Wait` both
  decoders are flushed, then the non-blank `OnLine` remainder.
- The decoder is a copy of the one in `internal/gates` (unexported there).
- `OnSpawn` is called right after `cmd.Start`, with `Pid` 0 when the start
  failed, and then the start error is returned. The Windows multi-line
  refusal comes before it, as in the TypeScript.
- The exit code is `cmd.ProcessState.ExitCode()`; a negative one (killed by
  a signal) is a nil `Code`, the TypeScript's `null`, which error texts print
  as `null`.
- **Ported as is, with a `// TODO(port):`:** when `ctx` is already done at
  the moment the process has started, no abort callback is registered and
  the process is not killed. A cancel after that kills the tree.
- `invokeCodex` gives the budget kill its own context,
  `context.WithCancel(context.WithoutCancel(ctx))`, and forwards `ctx` to it
  with `context.AfterFunc` only when `ctx` is not already done: the
  TypeScript's fresh `killer` controller with its `forwardAbort` listener.
  A budget kill therefore still works under an already-cancelled `ctx`.
- **Ported as is, with a `// TODO(port):`:** `invokeCodex` writes
  `schema.json` before the scratch directory's removal is armed, so a
  failed write leaves the directory in the OS temp directory.
- A missing executable is recognised in `AgentInvoker.Invoke` as an
  `*exec.Error` named after the provider wrapping `exec.ErrNotFound`, and
  reported with Node's text `spawn <provider> ENOENT`, not Go's.

## Consequences
- Callers' `OnLine` and `OnOutput` run on exec's copying goroutines with the
  run's mutex held: they must not block for long or call back into the run.
  Cancelling the context from `OnLine` (the codex budget kill) is safe,
  because `context.AfterFunc` runs its callback on another goroutine.
- A caller that cancels before invoking still gets a full agent run (or a
  codex run ended only by its timeout or its budget), exactly as the
  TypeScript does; fixing it is a one-line change here and in the
  TypeScript together. Such a run reports no provider failure, since
  `ctx.Err()` stands for `signal.aborted`.
- On the drain path a trailing incomplete sequence becomes one U+FFFD where
  Node drops it, as in ADR 0167.

## Alternatives considered
- Kill at once on an already-done context, as `RunGate` does: the better
  behaviour, but a silent divergence from the specification, which the port
  rules forbid for a bug.
- `exec.CommandContext`: its cancel kills only the direct child (cmd.exe on
  Windows) and cannot set `TimedOut` apart from an abort.
- Moving the decoder into a shared package: a refactor of T3's code outside
  this task's scope.
