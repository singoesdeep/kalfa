# 0069. Scope History gate results to the latest execution of each attempt

- **Status:** superseded by 0095
- **Task:** P1.6
- **Reversal cost:** moderate

## Context
ADR 0048 joined gate results by task and attempt number. On resume, the runner can reuse an attempt number, and a replacement can stop before producing every phase result. Task setup follows `task_worktree` and precedes `attempt_start`. With artifacts disabled, the runner omits both output paths from `setup_finished`. The runner also preserves the lane's gate results in the attempt record after a landing conflict.

## Decision
This supersedes ADR 0048 and carries forward its History routes, viewer selection, journal fetching, evidence links and run-level setup rules. Within a task, a matching `task_worktree` starts a new execution and clears previous phase results for that attempt. A matching `attempt_start` clears previous lane and landing results and preserves setup from the preceding cut. A repeated builder start without a matching cut clears the earlier execution's setup too. Setup joins by its artifact paths when present, or by the latest preceding worktree's attempt for that task. Gate results need a string name to join a row. The persisted record supplies landing gates after a revert and lane gates in the other outcomes, including conflicts.

## Consequences
History can display silent gates and pathless setup for a recorded attempt. Partial journals without execution boundaries still rely on matching phase events and setup paths. Artifact paths can be reused across executions, so existing log files can include output from an earlier execution.

## Alternatives considered
Adding execution IDs to state and journal events would make the joins explicit and would require coordinating changes across the writer, readers and older records. Joining solely by artifact paths would leave setup unavailable whenever artifact writing is disabled.
