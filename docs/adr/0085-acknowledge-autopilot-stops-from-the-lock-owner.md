# 0085. Acknowledge autopilot stops from the lock owner before `kalfa stop` reports success

- **Status:** accepted
- **Task:** C2.6
- **Reversal cost:** moderate

## Context
ADR 0058 has `kalfa stop` write a stop request keyed by the lock owner's pid and
acquisition time, then wait for the owner to release the lock. `stopRun`
(`src/runner/stop.ts`) treated any change of the lock as a successful stop and
printed `kalfa auto --resume`. But `runAutopilot` (`src/auto/index.ts`) saves a
terminal result, then awaits the `auto_end` notification while it still holds
the lock, and its `finally` releases the lock even when `writeReport` or
`saveChain` throws. In both cases the lock is released without a resumable
interruption, so stop reported a success that did not happen (finding
20261205-232222:A3:1). The finding asked for an acknowledgement tied to the
lock owner; its shape was open.

## Decision
This extends ADR 0058; it does not replace it. The owner acknowledges a stop
with a file `.kalfa/auto-stopped-<pid>-<hex startedAt>`, the same key as the
request file `auto-stop-…`.

- `runAutopilot` keeps `interruptionSaved`. Each `end()` resets it on entry and
  sets it only after `writeReport` and `saveChain` succeed with reason
  `interrupted`. Only the last `end()` counts, because a resume ends an inherited
  interruption and then continues the chain.
- In `finally`, before `release()`, `watchAutoStop().close(interruptionSaved)`
  writes the acknowledgement only if a stop request for this owner is pending.
  Without a request nothing is written, so normal runs leave no files.
- Once the lock changes, `stopRun` consumes the acknowledgement with
  `takeAutoStopAck`. With an acknowledgement it prints the resume hint and
  exits 0. Without one it says the lock was released without recording an
  interruption, points at `kalfa status`, prints no resume hint, and exits 1.

## Consequences
`kalfa stop` exit 0 now means a resumable interruption was saved. A stop that
races a chain ending on its own, or a checkpoint write that fails, now exits 1,
which a script calling `kalfa stop` must allow for. If `stop` gives up after its
30-second wait and the owner acknowledges later, the acknowledgement file stays
in `.kalfa/`. It is keyed to one invocation, so it can never acknowledge another
one, but it is a stray file. If the acknowledgement itself cannot be written,
stop reports failure even though the checkpoint exists. That errs on the safe
side, and `kalfa status` shows the truth.

## Alternatives considered
- Reading the chain state after the lock is released, and treating
  `lastStop: interrupted` as success. Rejected because it is not tied to the
  owner: a later invocation could have changed the chain in the meantime. It
  also cannot tell a checkpoint saved for this stop from one an earlier
  invocation left.
- Holding the stop request until notification finishes, and skipping the notify
  on stop. Rejected because it only covers the notification race and not a
  failed checkpoint write.
