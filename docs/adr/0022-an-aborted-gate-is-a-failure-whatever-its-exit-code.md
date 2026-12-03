# 0022. An aborted gate is a failure whatever its exit code, and its pipes are destroyed when it settles

- **Status:** accepted
- **Task:** F1.4
- **Reversal cost:** trivial

## Context
Review findings 20261203-124337:R1:3 and R1:2, both in `runShell` in
`src/gates/gates.ts`. R1:3: the abort handler started a tree kill but recorded
nothing, so a gate that exited 0 before the asynchronous Windows `taskkill`
reached it was reported `ok`. A signal that was already aborted when the gate
started never fired its listener, so that gate ran to completion and could
pass too (reachable through `runGates` after a non-required gate). R1:2: when
the bounded drain (ADR 0016) settled the gate, `child.stdout`/`child.stderr`
stayed open while a surviving descendant held them, which keeps the Node event
loop, and so the Kalfa CLI, alive until that descendant ends. The findings did
not say how a cancelled gate should be reported, or whether an
already-aborted gate should be spawned at all.

## Decision
`runShell` keeps a `cancelled` flag, set in the abort handler before
`killTree` runs. If the signal is already aborted when `runShell` starts, the
handler is called straight after the spawn: the gate is spawned and
immediately killed, through the same path as a mid-run abort. `runShell`
returns `cancelled`; `runGate` reports `ok: false` when it is set, keeps the
real exit code (or -1) in `exitCode`, and prefixes the output with
`Gate "<name>" was aborted.`, as a timeout is prefixed today. A timeout's
prefix wins if both apply. `finish` in `runShell` destroys `child.stdout` and
`child.stderr` every time the gate settles; output already delivered is in
`output` and the sinks, and anything a survivor writes later is dropped, as
before.

## Consequences
An abort can no longer turn into a pass, on any platform. `GateResult` has no
new field: callers that need to know the run was aborted still read the
runner's own signal. In the task loop (`runGates` in `runner.ts`) an aborted
gate is recorded as `gate_failed` with a "retry" decision, and the attempt
loop then breaks on the signal, as it already did for a gate killed mid-run.
The run-level setup (`runSetup`) has no abort check, so a setup command run
under an already-aborted signal now fails setup, with "was aborted" in its
output, where it used to run to completion. An already-aborted gate still
costs a process spawn. Destroying the pipes means output written during
the drain window after settling is lost (it already was ignored), and a
survivor that writes to its closed pipe may get EPIPE/SIGPIPE — acceptable for
a process Kalfa already tried to kill or has stopped waiting for.

## Alternatives considered
- Do not spawn when the signal is already aborted and return a synthetic
  result: skips a process, but adds a second result-building path in
  `runGate`; the spawn-and-kill path is the one already tested.
- Add a `cancelled`/`aborted` field to `GateResult`: changes the state schema
  for information the runner already has.
- Destroy the pipes only on the drain path: on `close` they are already done,
  so destroying unconditionally is simpler and equivalent.
