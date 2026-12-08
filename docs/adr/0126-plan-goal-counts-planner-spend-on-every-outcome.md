# 0126. `planGoal` counts the planner's spend itself, so failed outcomes report what was spent

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
`planGoal` (src/queue/plan-goal.ts) must report `costUsd` on every outcome,
"0 when unknown on error". `generatePlan` returns its cost only on success.
`PlanGenerationError` and `PlannerUnavailableError` carry no cost, so the cost
of three paid repair attempts would be lost when planning fails.

## Decision
`planGoal` wraps the planner in a counting invoker: `Object.create(planner)`
with `invoke` overridden to sum each run's `costUsd`. Provider and label come
from the real planner through the prototype, so `PlannerUnavailableError`
still names the right provider. `invalid` and `unavailable` outcomes report
that sum, and `planned` reports `generatePlan`'s own `costUsd`. A spec failure
reports 0 because the planner never ran. Errors that are not a
`PlanGenerationError` are rethrown.

## Consequences
- Queue cost accounting (`--max-cost`) sees money spent on a goal that failed
  planning.
- The wrapper assumes `generatePlan` uses only `invoke`, `provider` and
  `label`. Another invoker method would still be reached through the
  prototype, but what it spends would not be counted.

## Alternatives considered
- Reporting 0 on every error. The task allows it, but it under-reports a goal
  that used three planner attempts. Rejected.
- Adding `costUsd` to `PlanGenerationError`. That changes a shared error class
  for every caller of `generatePlan`, which is outside this task. Rejected.
