# 0130. A queue counts only the goals it started, by `startedAt`, for stacking, `--max-goals` and its final branch

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
The queue's working copy of the goals comes from the checkout's
kalfa.queue.json. After a user merges an earlier queue's final branch, that
file already holds `done` goals with `startedAt` and `finalBranch` from the
earlier queue. Step 4 says a goal stacks on the most recent earlier goal's
final branch, and `--max-goals` counts "goals this queue started". The task
gave no field that records which goals a queue started.

## Decision
A goal belongs to this queue when its `startedAt` is at or after the queue's
`startedAt`. The ISO timestamps compare as strings. Those goals, in `startedAt`
order, are what:
- the stacking base reads: the latest earlier one whose `finalBranch` still
  exists, then `initialPlan.finalBranch`, then the queue's `baseSha`;
- `--max-goals` counts;
- `queue.finalBranch` is taken from.

A goal put back to `pending` after a fatal planner failure drops its
`startedAt`, so it is not counted twice.

## Consequences
A goal finished by an earlier queue never becomes a stacking base, so a new
queue starts from the user's HEAD as Q2 step 5 says. The rule depends on
clocks moving forward. A checkout whose file holds a `startedAt` in the future
(clock skew between machines) would count that goal as this queue's.

## Alternatives considered
- Adding a `startedGoals` list to the queue state. That is a second record of
  facts the goals already hold, and the two could drift apart.
- Counting every non-pending goal. A goal finished by an earlier queue would
  use up `--max-goals` and become the first goal's base.
