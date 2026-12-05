# 0052. Plan open findings at the chain threshold

- **Status:** accepted
- **Task:** A2
- **Reversal cost:** trivial

## Context
A2 counts open findings across all runs in the chain, while standalone followup plans against only the requested run's findings. A2 specifies when severity should trigger another round but leaves open whether that round should also schedule lower-severity findings. The ledger can include records from older chains.

## Decision
Preview the ledger merge in memory to evaluate stop rules and report the last run's findings even when there is no follow-up commit. Use all open findings belonging to this chain at or above the configured severity when generating an autopilot plan. Store every finding read from the reviewed run in the ledger whenever committing a follow-up. Use the chain position plus one as the follow-up planner's round and pass the autopilot cap through to that planner. A zero cap allows only the initial run. Standalone followup retains its existing target and round calculation.

## Consequences
An earlier eligible finding remains actionable if a follow-up task blocked or missed it. Lower-severity entries can remain open in the final report even when a chain converges. Findings of the final run are available in the report and review artifacts, with no follow-up commit needed to record them.

## Alternatives considered
Planning only the newest run's findings can strand open findings from earlier rounds and can yield no plan despite the chain being eligible to continue. Scheduling all open findings would spend budget on findings below the configured threshold and could include findings from unrelated runs.
