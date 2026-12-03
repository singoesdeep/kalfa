# 0020. When `taskkill` fails for a gate on Windows, `killTree` kills the shell itself, behind an opt-in `fallback` option

- **Status:** accepted
- **Task:** F1.6
- **Reversal cost:** trivial

## Context
Review finding 20261203-124337:R1:1: on Windows `killTree` ran `taskkill /T /F`
fire and forget (ADR 0016), swallowing an async spawn error (ENOENT) and
ignoring a nonzero exit. If taskkill failed, the gate's `cmd.exe` stayed
alive, `exit` never fired, and `runShell`'s bounded drain never started — the
gate hung past its timeout. The suggestion asked for a fallback for gates
while preserving the provider's behaviour, which left open whether the
provider should get the fallback too and how callers opt in.

## Decision
`KillTreeOptions` gains `fallback?: boolean` (Windows only). `killTree` listens
to the taskkill process's `error` event and to `exit` with a nonzero code;
on either, if `fallback` is set and the child has neither `exitCode` nor
`signalCode`, it calls `child.kill('SIGKILL')` once. `runShell` in
`src/gates/gates.ts` passes `fallback: true` on timeout and abort;
`runProcess` in `src/agents/provider.ts` is unchanged.

## Consequences
A gate whose taskkill fails now returns about `STDIO_DRAIN_MS` after its
timeout, as the shell's exit starts the drain. Only the shell dies: the real
command (a grandchild) keeps running, as on POSIX without `ps` (ADR 0016).
The agent runner still hangs in the same situation; extending the fallback to
it is a one-argument change if wanted. Kill failures are still not reported.

## Alternatives considered
- Apply the fallback to every caller: probably harmless, but the finding
  explicitly asked to preserve the provider's behaviour.
- Await taskkill and report its failure: the timeout path has no one to
  report to, and making `killTree` async ripples into both callers.
