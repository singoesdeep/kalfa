# 0133. A queue fails a goal whose planner moved HEAD in its planning worktree

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
docs/QUEUE.md Q2 says the planner works in a worktree of the goal's base
"read-only", and that the plan is committed on that base as
`kalfa: plan goal <id>`. Goals stack, so each goal's chain must start from
its base plus that one commit. Nothing enforced the read-only part. A planner
that committed in its detached planning worktree had its commit placed under
the plan commit. The goal's chain, and every later goal stacked on it, then
carried work nobody reviewed as part of a plan. The spec does not say what to
do in that case.

## Decision
`runQueue` records the planning worktree's HEAD sha right after
`git worktree add --detach`. If the planner returns `planned` and the
worktree's HEAD is no longer that sha, the queue does not write or commit the
plan. The goal is `failed` with the reason `the planner moved HEAD of the
planning worktree from <base> to <now>; the plan was not committed`, the
planning worktree is removed, and the queue moves on to the next goal, the
same way it handles an invalid plan. The planner's other uncommitted edits
never reach the plan commit, because `git commit --only` already commits just
the two paths.

## Consequences
A plan commit always has the goal's base as its direct parent, so stacking
holds. A planner that commits by mistake costs its goal rather than the whole
queue. The planner's commit is lost with the worktree, since it was only
reachable from that detached HEAD. A later task that wants planners to commit
on purpose has to change this check.

## Alternatives considered
- Reset the worktree to the base before writing the plan. This silently
  discards what the planner did and hides a broken planner.
- Stop the queue resumably. The fault is specific to this goal's planning, and
  resuming would replan with the same planner, so it was not used.
- Commit on top of the planner's commit. This breaks the stacking guarantee
  and mixes work into the chain's start point that no reviewer sees as a plan.
