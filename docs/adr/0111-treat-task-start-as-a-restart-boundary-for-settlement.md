# 0111. Treat `task_start` as the start of a new task execution when deciding whether an attempt settled

- **Status:** accepted
- **Task:** F3.5
- **Reversal cost:** trivial

## Context
`attemptGateResults` (`src/panel/ui/js/lib/artifacts.js`) accepts
`task_blocked` as the end of an execution only once that execution's builder
started (`started`). ADR 0103 treats an execution as interrupted when a
boundary for a lower attempt number comes before it ends. A serial resume
that hits the budget before attempt 1 journals only `task_start` and then
`task_blocked` (`runTaskAttempts` in `src/runner/runner.ts`). It journals no
`task_worktree` and no `attempt_start`. So for attempt 1 no lower boundary
exists, `started` still held from the interrupted execution, and the new
block settled that execution. History then showed an older execution's
persisted gates as if they were the interrupted one's (finding
20261207-055613:F2.7:2).

## Decision
This extends ADR 0103 and does not replace it. A `task_start` for the task
starts a new task execution. If the journal shows an execution of the
attempt that has not ended, that execution becomes abandoned. Nothing after
it settles it until a new boundary of the same attempt starts a new
execution. `task_start` also clears `started`, so a later `task_blocked`
settles an execution only when its builder started after the task's latest
`task_start`. An execution that had already settled stays settled.

## Consequences
This relies on the runner journalling `task_start` only at the top of
`runTaskAttempts`, once per task execution, and never between an attempt's
record and its settlement. A lane landing recut stays inside the same
execution and journals no `task_start`, so it is unaffected. A journal
without `task_start` (older runs) behaves as before.

## Alternatives considered
- **Clear only `started`:** this fixes the budget case, but a later
  settlement of another kind could still settle the interrupted execution.
  The finding asks for `task_start` to end that execution's eligibility, and
  marking it abandoned does this the same way ADR 0103 already does.
- **Require an `attempt` on `task_blocked` that matches:** budget blocks
  carry the loop's attempt number even though no attempt started, so the
  number does not distinguish them.
