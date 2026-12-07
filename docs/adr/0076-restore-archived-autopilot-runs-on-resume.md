# 0076. Restore archived autopilot runs on resume

- **Status:** accepted
- **Task:** E1.2
- **Reversal cost:** moderate

## Context

An orderly interruption sets the runner's `finishedAt` and leaves the chain resumable. A subsequent run can then replace the interrupted round's current state, saving it under its run directory per ADR 0014. ADR 0051 required the operator to recover that state before resuming the chain, which left an unattended invocation unable to advance.

## Decision

This record supersedes ADR 0051. Hold the repository run lock across rounds and update its run ID on entry to each round. Save the next round's ID and pinned starting commit before launching it. Reuse a completed round backed by a matching `run_end` event. Save the branch tip before follow-up, and reuse a committed follow-up when its parent is the saved tip and its subject and plan identify the expected follow-up.

When autopilot invokes an unfinished round, allow its state store to load the round's archived record if the current record belongs to a different run or is absent. Use the same state reader and migration rules as current state, and require the archive's run ID to match. Keep the displaced current record in its own run directory before making the restored state current through the existing atomic write. Continue to refuse to replace another run's unfinished current state.

Record interrupted invocations with a report, an `auto_end` event and the configured notification. Use `lastStop: interrupted` while keeping the phase resumable. Reserve `endReason` for terminal outcomes. A resume following an unreported crash records the earlier interruption from the checkpoint before continuing.

## Consequences

Completed tasks, attempt history and spend survive a change of current run. The restored round becomes current for status and watches, and the intervening run remains available through its archive. Recovery requires readable archives when present. Git, state, report, journal and notification writes are separate, so a crash can still interrupt delivery of the terminal event or notification.

## Alternatives considered

Keeping the operator recovery requirement strands unattended chains. Rebuilding the record from Git and artifacts risks losing attempt history, spend and other state. Allowing every state store to load archives would change how standalone callers start runs, so autopilot opts in.
