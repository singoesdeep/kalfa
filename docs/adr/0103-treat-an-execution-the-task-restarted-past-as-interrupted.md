# 0103. Treat an attempt's execution as interrupted when the task restarts at a lower attempt before it ends

- **Status:** accepted
- **Task:** F2.7
- **Reversal cost:** trivial

## Context
ADR 0095 applies an attempt record's gate results only once the journal
shows the attempt's latest execution ended, and counts `task_done`,
`task_landed`, `task_landed_over_review`, `landing_conflict` and
`landing_reverted` for the task as that evidence whatever attempt journalled
them. Resume restarts a task at attempt 1 (the attempt loop in
`src/runner/runner.ts` starts at 1), so the journal can hold: attempt 2
recorded a landing failure; a later execution of attempt 2 was interrupted
before writing its record (`task_interrupted`, which 0095 rightly ignores);
the next resume finished on attempt 1 with `task_done`. That `task_done`
settled the interrupted attempt 2, and History showed the first execution's
landing failure on it again (finding 20261206-153903:F1.7:1).

## Decision
This supersedes ADR 0095 and carries forward all of its rules, adding one.

In `attemptGateResults` (`src/panel/ui/js/lib/artifacts.js`), once the
journal shows an execution of attempt *n*, a boundary (`task_worktree` or
`attempt_start`) of the same task with an attempt number lower than *n*,
seen while that execution is not yet settled, marks it abandoned: the task
was restarted, so that execution was interrupted without writing its
record. No later event settles an abandoned execution; only a new boundary
for attempt *n* starts a fresh one. A lower-numbered boundary after the
execution settled changes nothing, so a record of a finished execution
still applies after a later resume.

## Consequences
The previous execution's record is not shown on an attempt whose latest
execution was interrupted, whatever the task does afterwards. The cost: an
execution of attempt *n* that wrote its record and was interrupted before
journalling its settling event is now never settled once the task restarts
lower and finishes there, so History shows only the journal's results for
it, without the record's extras (under 0095 that later completion would
have settled it). The journal cannot tell that case from one where no
record was written. Within one
execution of the task attempt numbers only rise, so a lower boundary can
only come from a restart. If the runner ever cuts a worktree or starts an
attempt with a lower number inside one execution (re-running an earlier
attempt), this rule would wrongly hide the later attempt's record; such a
change must revisit it.

## Alternatives considered
- **Require settlement events to carry attempt *n*:** `task_done` and the
  landing events carry `attempt`, but `task_landed_over_review` does not,
  and a later attempt's boundary (which 0095 counts) never carries *n*; it
  would also not cover a restart that ends in an event for a later attempt.
- **Add an execution id to records and journal events:** rejected again for
  the reason ADR 0069 and 0095 give: it changes the writer, the state
  schema and every reader for a display fix.
