# 0056. Carry landed review blockers by attempt

- **Status:** accepted
- **Task:** A6
- **Reversal cost:** moderate

## Context

A6 requires follow-up to carry blockers from all attempts of a task that
landed over review, and to keep the severity originally assigned to each
finding. ADR 0008 assigns IDs by position in the latest review. An earlier
attempt can use the same positions, and the blocking threshold of the run
can differ from the threshold used by autopilot or by a later configuration.

## Decision

Persist the attempt count, original blocking threshold, redacted finding
summaries and evidence directory with the task's done status. Preserve the
parsed reviews needed by follow-up when general artifact capture is off.

Keep the latest review's existing IDs and qualify earlier blockers as
`<runId>:<task>:a<attempt>:<position>`. This extends the latest-attempt rule
in ADR 0008 for landed review churn. Apply ADR 0010's unreadable-review
handling to each required attempt. Mark entries for the blockers that
landed over review so autopilot counts and schedules them at any
`fix_severity`. The round, stall and cost limits still apply.

Use the existing passing-task landing paths, including their commit
configuration and parallel combined-tree gate checks.

## Consequences

Follow-up keeps stable identities and can recover the blocker set from
archived run state after the configuration changes. A landed task needs
readable evidence from every reviewed attempt. Consumers that display
finding IDs need to allow an attempt segment for historical blockers.

## Alternatives considered

Renumbering all findings across attempts would change the latest review's
IDs. Promoting every carried finding to blocker severity would lose the
reviewer's rating. Reading only the final review would omit earlier
blockers.
