# 0350. A round of a chain keeps its own copy of what was only reviewed, and `checked` decides what counts

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** moderate

## Context

REPORT.md is written from `AutoRound` values, so it needs the reviewed tasks
there. Left open were the shape of the field, where a title comes from (a task
record has none), what makes a task count as reviewed only, and how a report
that lies outside the run's worktree refers to a product.

## Decision

- `AutoRound.reviewed`, after `protected` and omitted when empty, is a list of
  `{taskId, title?, kind, criteria?, products?}`. This extends the order in
  ADR 0201. `captureTasks` rebuilds the list each time it runs.
- Titles are read afterwards from the plan the round's run ended on, the same
  one a follow-up retries tasks from. If it cannot be read, the title is left out
  and the round goes on.
- A task counts when it is `done` and its record has `checked`. `kind` alone does
  not count: a product that blocked and that the user then rewrote as a build
  task keeps its old `kind`.
- The predicate, the count, the sentence and the criterion lines are in
  `internal/state/reviewed.go`, for every report to use.
- TASKS.md links the products. REPORT.md names their paths and the branch.
- The queue report has one sentence for the whole queue, under its counts of
  done and failed goals, and counts the initial plan's chain too.
- A run's notification payload gets `reviewedNotTested`, a number, only when it is
  above zero. A run that is a round of a chain sends it too.

## Consequences

- A chain's report can be written again after its runs' state is gone.
- The verdicts are stored twice, in the run record and in the chain file.
- An unknown key inside a stored criterion is lost when a chain is saved again,
  as ADR 0201 already has it for the other nested values.
- Chains saved before this have no `reviewed`, so their reports do not have the
  section.
- `auto_end` and `queue_end` notifications do not carry the count. Their
  `reportPath` leads to it.

## Alternatives considered

- **Reading each round's run record when the report is written**: records are
  archived and restored, and the report would then depend on all of them.
- **A title on the task record**: it would change the state of every run.
- **Links from REPORT.md into the worktree**: they break when the worktree is
  removed, and the products are not in the checkout until the branch is merged.
- **One sentence per goal in the queue report**: it repeats itself, and each
  chain's report has the detail.
