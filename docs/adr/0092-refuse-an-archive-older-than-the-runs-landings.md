# 0092. Refuse a run's archive when the journal shows a landing over review that the archive lacks

- **Status:** accepted
- **Task:** F1.5
- **Reversal cost:** trivial

## Context
ADR 0082 lets `readRunFindings` fall back to `.kalfa/runs/<id>/state.json`
when the current state cannot be read or belongs to another run. ADR 0076
lets autopilot restore an archived run, make it current and advance it, and
it leaves the archive in place. If that run then lands a task over review and
its live state becomes unreadable or goes missing, the fallback reads a
snapshot taken before the landing. That snapshot has no `landedOverReview`,
so follow-up succeeds and leaves out the task's earlier-attempt blockers
(finding 20261206-001551:C2.3:2). The runner writes a
`task_landed_over_review` journal event (`markTaskDone` in
`src/runner/runner.ts`) whenever it stores a landing. `task_restarted` only
resets tasks that were not done, so a landing is never undone.

## Decision
This amends ADR 0082. Whenever `readRunFindings` uses the archive instead of
the current state, it first reads `.kalfa/journal.jsonl`. Consider each
`task_landed_over_review` event for the run. If the archive does not show
that task as `done` with `landedOverReview.attempts` at least the event's
`attempts`, the archive is stale. `readRunFindings` then throws an error that
names the archive, the task and the attempt count. The error includes the
current state's error when there is one, and tells the operator to restore
`state.json`. The error is raised both when the state file is unreadable and
when it is missing. In either case, going on would drop blockers. Nothing is
written, as with any other `followup` failure.

## Consequences
A stale archive can no longer yield an incomplete ledger or plan. Recovery
needs a readable `state.json` for the run. Staleness is detected only from
the journal. If the journal was reset, trimmed or lost, a stale archive is
still accepted, as under ADR 0082. Other ways a run can advance, such as new
attempts that did not land over review, are not checked. They do not change
what `readRunFindings` reads from the record. Every fallback read now also
scans the journal.

## Alternatives considered
- Comparing the archive with the per-attempt artifact directories fails
  because the archive does not count attempts reliably. Earlier fixtures and
  older records hold tasks with no attempt history, and an interrupted
  attempt can leave a directory that state never recorded.
- Comparing file modification times is not reliable across copies and
  checkouts.
- Rebuilding `landedOverReview` from the journal event would mean guessing
  the blocking severity, which the event does not carry. ADR 0010 rejects
  guessing when evidence is missing.
