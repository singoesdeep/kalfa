# 0328. In a lane, gate-passed work whose review cannot run for budget lands through the landing like any passed attempt

- **Status:** accepted
- **Task:** L2
- **Reversal cost:** trivial

## Context
ADR 0323 (Go-only, after the TypeScript) lands gate-passed work as
unreviewed when the review cannot run for budget. It covers both "no budget
left before the review" and "the review stopped at its own budget". Both
paths call `landUnreviewed` and then `completeTask`. That commits in
`ctx.dir` and marks the task done.

In a lane, `ctx.dir` is the lane's worktree. `completeTask` there would
commit on the lane's scratch branch and mark the task done without it ever
reaching the run branch, and the lane's discard would then delete that
work. The TypeScript has no such path, so it does not say what to do, and
no `G3:lanes` marker pointed at it.

## Decision
In a lane, both paths call `laneLand` instead of `completeTask`, with:

- the same attempt extra: `stoppedBy: "review_budget"`, the gates, and the
  review's cost where there was one;
- `unreviewed` set to the same "why" that `landUnreviewed` would have used.

When the landing succeeds, `laneLand` records the attempt, then emits and
journals `review_unaffordable`. Its reason is "landed unreviewed: <why>; the
gates passed", the same as `landUnreviewed`. Then it writes the commit
decision with that reason. This is the order `landUnreviewed` uses.

When the landing fails (a conflict, or a revert after the gates re-ran),
the attempt is recorded as `gate_failed` with `landing` set, and
`stoppedBy` is cleared. It is then retried from the new tip, like any other
failed landing.

## Consequences
- Unreviewed work in a lane reaches the run branch with its rebase, its
  combined-tree gates and its ADR renumbering, like any other landing.
  Status, the board and followup see it as they see unreviewed work in a
  serial run.
- A failed landing of unreviewed work costs an attempt. The retry may then
  find the review affordable, or not.
- `laneLand` has one more input than the TypeScript's.

## Alternatives considered
- **Leave `completeTask` on these paths.** The work is lost when the lane is
  discarded. Rejected.
- **Block the task in a lane instead.** That throws away work ADR 0323
  decided to keep. Rejected.
