# 0095. Apply an attempt record's gate results only when the journal shows the latest execution ended

- **Status:** superseded by 0103
- **Task:** F1.7
- **Reversal cost:** trivial

## Context
ADR 0069 scopes History's gate results to the latest execution of an
attempt number (resume restarts a task at attempt 1, so a number can be
executed more than once) but then let the persisted attempt record override
the journal unconditionally: landing gates after a revert, lane gates
otherwise. The record of an execution is written only when that execution
ends, and `src/panel/data/runs.ts` serves the last record with a given
number. So while a resumed execution of attempt *n* is running, or after it
was interrupted before writing its record, the record History receives is
the previous execution's, and its landing failure was shown as if it
belonged to the running one (finding 20261206-001551:P1.6:1). Records carry
no execution identifier or timestamp to match against.

## Decision
This supersedes ADR 0069 and carries forward all of its rules except the
unconditional record override, which becomes conditional.

`attemptGateResults` (`src/panel/ui/js/lib/artifacts.js`) applies the
record's gates only when the record can belong to the latest execution:
- the journal shows no execution boundary (`task_worktree` or
  `attempt_start`) for this task and attempt at all — a partial or
  unavailable journal, the fallback 0069 relied on; or
- after the latest such boundary the journal shows the execution ended:
  one of `task_done`, `task_landed`, `task_landed_over_review`,
  `landing_conflict`, `landing_reverted` for the task; a boundary for a
  later attempt number of the task; or `task_blocked` once that execution's
  `attempt_start` was seen. The runner (`src/runner/runner.ts`) journals
  each of these only after it has called `record(...)` /
  `store.addAttempt(...)` for that attempt. `task_blocked` before the
  builder starts (a failed lane setup in `laneCut`, a budget stop before
  `attempt_start`) writes no record, and `task_skipped` never follows one,
  so neither of those settles an execution.

Otherwise only the journal's own results for the latest execution are used.

## Consequences
History no longer shows a previous execution's landing failure, or its lane
gates, while the attempt is being executed again. An execution that writes
its record and is then interrupted without any of the listed events (the
runner journals `task_interrupted` in that case, which also follows an
execution that wrote nothing, so it cannot count) shows the journal's
results without the record's extras until a later event settles it; the
journal's `gates_done` and `landing_gates` still carry each gate's name and
outcome. A new runner path that writes a record must journal one of the
listed events (or start the next attempt) for History to use the record.

## Alternatives considered
- **Use the record for a folder only when the latest execution journalled
  that folder's results** (`gates_done` / `landing_gates`): the new
  execution's `gates_done` is journalled before review, long before its
  record, so the old record's lane gates would override the new results
  during review.
- **Treat every `task_blocked` and `task_skipped` as settling:** a lane
  resumed and blocked by its setup would show the previous execution's
  landing failure again.
- **Count records against executions:** an interrupted execution writes no
  record, so the counts do not identify which execution a record came from.
- **Add an execution id to records and journal events:** explicit, but it
  changes the writer, the state schema and the readers for a display fix;
  ADR 0069 rejected it for the same reason.
