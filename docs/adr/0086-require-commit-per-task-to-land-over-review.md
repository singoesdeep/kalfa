# 0086. Require `commit_per_task: true` when `on_review_churn` is `land`

- **Status:** accepted
- **Task:** C2.6
- **Reversal cost:** trivial

## Context
A6 says a task landed over review has its last attempt committed on the run
branch. On a sequential run with `commit_per_task: false`, `completeTask`
(`src/runner/runner.ts`) marks the task done, journals
`task_landed_over_review`, and lets dependents start, but nothing is committed
(finding 20261205-232222:A6:1). The finding offered two remedies: reject the
combination, or commit landed tasks explicitly.

## Decision
`ConfigSchema`'s `superRefine` (`src/config/schema.ts`) rejects
`policy.on_review_churn: land` together with `policy.commit_per_task: false`.
The message says the setting needs `commit_per_task: true`. This follows the
existing `parallel > 1` rule, which is placed and worded the same way. The
CLI paths that build a `Runner` (`kalfa run` in `src/cli/program.ts` and
`kalfa auto` in `src/cli/auto.ts`) load their config through `loadConfig`
(`src/config/load.ts`), which applies this schema. So does the runner test
harness.

## Consequences
The mistake is reported when the config loads instead of at the end of a night.
A project that wants churn landing must commit per task. That is already the
default, and autopilot already requires it. The runner does not check the
combination again, so a `Runner` built in code from a config that skipped the
schema could still reach the uncommitted path.

## Alternatives considered
Committing landed-over-review tasks explicitly with `commitAll`. Rejected because,
with `commit_per_task: false`, the tree also holds every earlier task's
uncommitted work, so that commit would sweep their changes in under this task's
name. Committing only this task's files would need a per-task change set the
runner does not track in place.
