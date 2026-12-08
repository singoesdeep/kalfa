# 0096. Require the owner's acknowledgement before `kalfa stop` suggests resuming over a stale autopilot lock

- **Status:** accepted
- **Task:** F1.8
- **Reversal cost:** trivial

## Context
Finding 20261206-001551:C2.6:2. ADR 0085 made `kalfa stop` require the lock owner's acknowledgement before it
reports a stopped autopilot as resumable. It covered only a live owner. `stopRun` (`src/runner/stop.ts`) has an
earlier branch for a lock whose pid is no longer alive. That branch treated `kalfa auto` like `kalfa run`: it
printed `nothing is running`, suggested `kalfa auto --resume` and exited 0. An autopilot that saved a terminal
result and then died before releasing its lock got the same output, so stop suggested resuming a chain that had
already ended. The lock alone cannot tell these cases apart. Neither the finding nor the code said what stop should
say when the owner is dead.

## Decision
A dead `kalfa auto` owner is now handled separately from a dead `kalfa run` owner:

- If `readAutoStopAck(cwd, stateDir, lock)` finds an acknowledgement keyed by that pid and `startedAt`, stop prints
  `nothing is running`, says the owner recorded an interruption but left its lock, prints the resume hint and
  exits 0.
- Without one, stop reports the stale lock, says the chain may have ended or its checkpoint may not have been saved,
  points to `kalfa status`, prints no resume hint and exits 1.

In both cases stop kills nothing and leaves the lock, journal and state alone, as it already did for a dead run.
The stale-lock branch for `kalfa run` is unchanged.

## Consequences
For autopilot, exit 0 from `kalfa stop` now has one meaning: the owner saved a resumable interruption. An autopilot
that crashed mid-chain without ever being asked to stop leaves no acknowledgement. `kalfa stop` now exits 1 for it
and sends the operator to `kalfa status`, even if `kalfa auto --resume` would have worked. The operator has to take
that one extra step. A script that ran `kalfa stop` to clear a stale autopilot lock must allow for exit 1.

`AUTO_STOP_ACK_TTL_MS` (ADR 0090) is applied only when acknowledgements are pruned, and they are pruned only when
a later `kalfa stop` sends a stop request to a live autopilot owner (`requestAutoStop` calls `pruneAutoStopAcks`).
The stale-lock branch does not prune, and `readAutoStopAck` checks only that the acknowledgement file exists, not
its age. An acknowledgement older than the TTL therefore still produces the resume hint for its stale lock. The
stale branch stops suggesting resume only after such a later live stop request has pruned that acknowledgement.

The "autopilot exited before releasing its lock" message inside the live-owner wait loop still suggests resuming
without checking for an acknowledgement. This record does not change it.

## Alternatives considered
- Reading the chain state (`lastStop: interrupted`, or a terminal phase) to decide whether to suggest resume. Rejected
  for the same reason ADR 0085 gives: the chain state is not tied to the owner the lock names, so a later
  invocation's writes could be mistaken for this owner's.
- Keeping exit 0 and dropping only the resume hint. Rejected because the finding asks for no success
  without an acknowledgement, and exit 0 would contradict ADR 0085's meaning of a successful autopilot stop.
