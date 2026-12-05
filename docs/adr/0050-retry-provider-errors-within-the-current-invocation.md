# 0050. Retry provider errors within the current invocation

- **Status:** accepted
- **Task:** A0
- **Reversal cost:** moderate

## Context
Provider outages can interrupt a builder, reviewer, second opinion, or mid-run replan. The spec leaves open where the wait budget starts, how parallel lanes react, and how much of an interrupted attempt has to be restored on resume.

## Decision
Interpret diagnostics at the CLI boundary. Start a wait budget at the first transient error of each logical invocation, including the time taken by subsequent retries. Retry the same invocation in the same attempt. If the next retry would fall outside the budget, wait out the remainder and stop. A reset without a time zone uses the runner's local zone.

After an unavailable provider stops the run, wake other provider waits and stop launching tasks. Already issued calls can finish and their tasks can land if no new provider call is needed. Leave a paused task pending. Park uncommitted serial work in a stash when committing per task, and retain paused lane worktrees for the existing recovery path. Resume by running the task from its normal entry point. Keep known spend in the task total even when the interrupted call or review produces no attempt record. Reuse the optional `stoppedEarly` field for the provider reason and return exit code 1 from the CLI.

## Consequences
Run state and the resume command keep their existing formats. A reviewer that recovers before the deadline can review the existing diff without rerunning the builder. A reviewer outage that stops the run can require paying for the builder again after resumption. Independent calls have independent wait budgets, so a sequence of separate outages can keep the run alive for longer than one budget.

## Alternatives considered
Retrying at the task boundary would rerun gates and successful calls, including a builder whose work was ready for review. Persisting a checkpoint for each phase would allow a more precise restart but would introduce new state and recovery rules for partially written artifacts. A single time budget for the entire run would let one recovered incident consume the allowance for a later unrelated outage.
