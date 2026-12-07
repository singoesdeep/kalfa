# 0051. Checkpoint autopilot interruptions for resume

- **Status:** superseded by 0076
- **Task:** A2
- **Reversal cost:** moderate

## Context
The stop table calls interruption an end, while resume must continue an interrupted run or finish committing its follow-up. A terminal end reason disqualifies a chain from resume. Starting a new run and committing a follow-up each cross a boundary between Git and the chain state file.

## Decision
Keep one repository run lock across rounds and update its run id atomically when entering a new round. Save the next run id and pinned starting commit before launching it. For a finished run, record the branch tip before invoking followup. On recovery, reuse a completed run with its matching `run_end` event. Reuse a follow-up commit already at the tip if its parent is the saved tip and its subject and plan identify the expected follow-up.

An observed interruption writes the report and emits `auto_end` for that invocation. Save it as `lastStop: interrupted` while keeping the phase resumable and reserving `endReason` for a terminal outcome. Invoke the configured chain notification once per reported stop.

## Consequences
An orderly stop or caught error leaves a report that a later invocation replaces with its current outcome. A hard kill cannot execute the report or notification hook. The next resume records the interrupted invocation from the last durable checkpoint before proceeding. Git, chain JSON, the journal and the notification command have independent writers, so the final report and state can survive a crash that prevents delivery of the terminal journal event or notification. A user who starts another run and replaces an unfinished run's current state must recover that run before resuming the chain.

## Alternatives considered
Saving `endReason: interrupted` and allowing it as an exception would weaken the end-reason invariant for status, resume and future consumers. Releasing the lock between rounds would let a standalone run replace current state during follow-up.
