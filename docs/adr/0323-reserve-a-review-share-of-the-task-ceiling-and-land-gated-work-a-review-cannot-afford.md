# 0323. Reserve `policy.review_budget_share` of the task ceiling for the review, and land gate-passed work whose review cannot run for budget as unreviewed

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** moderate

## Context

HANDOFF H3b: with a $12 task ceiling a builder spent $8.66 and the reviewer
was stopped by `--max-budget-usd` on what was left, which blocked the task
although its gates passed. The task asks for `policy.review_budget_share`
(0 to 0.9, default 0.2 when review is on): the builder's `--max-budget-usd`
(and codex's estimated-cost kill) is capped at the task's remaining budget
minus the reserve, the review gets at least the reserve, and a review that
still cannot run for budget is reported and does not block a task whose
gates passed.

Open points: a share of what (the ceiling, or what is left per attempt);
what happens when only the reserve is left; behaviour without a task
ceiling; whether run and chain ceilings yield to the reserve; per-task
`review: false`; what "gates passed" means for a task with no gates; how
"reported as such" is recorded.

## Decision

- `config.Policy.ReviewBudgetShare` is an optional number, 0 to 0.9
  inclusive (`review_budget_share`), following the `max_cpu_busy` pattern:
  nil when absent, so configs without it parse as before, and
  `ReviewReserveShare()` returns 0.2 when it is nil.
- The reserve is `share × max_task_cost_usd`, a fixed amount per task, not
  a share of what is left. It applies only when the task is reviewed (the
  task's `review` overrides `policy.review`, and a reviewer exists) and
  there is a task ceiling; otherwise it is 0 and nothing changes.
- Before every attempt, `Runner.builderBudget` takes the reserve out of
  what is left of the task ceiling (ceiling − task spend − reserve). It
  binds when it is below the run or chain remainder, and the same value
  goes to `grant` and to the builder's `MaxBudgetUsd`, which drives both
  claude's flag and codex's kill. When nothing above the reserve is left,
  the attempt stops at the task ceiling ("what is left is the review
  reserve"), as any task ceiling hit does: the builder is never started
  with a zero or negative budget.
- The first review's allowance is `budgetAtLeast(task, builderCost,
  reserve)`: the task level is raised to at least the reserve even when the
  builder overshot into it. Run and chain ceilings are not raised; they stay
  hard. A second opinion gets no reserve.
- If the review's allowance is still hit (a run or chain ceiling), or the
  review returned an error after stopping at its own budget, and this
  attempt's gates proved the work (at least one gate ran, and every gate
  that ran passed), the task lands: the attempt is recorded `passed` with
  `stoppedBy: review_budget`, the journal gets a `review_unaffordable`
  event, and the commit decision's reason says `landed unreviewed: … ; the
  gates passed`. A task with no gate that ran is blocked as before, because
  nothing verified it.

## Consequences

- With review on and a task ceiling, every builder budget is 20% lower by
  default than before. A plan tuned to the old numbers may hit the task
  ceiling sooner on retries, since the reserve is kept back on every
  attempt.
- A run or chain ceiling can now let one more task land (unreviewed) before
  it stops the run; the next attempt's budget check still stops it.
- Unreviewed work lands on the branch. It is visible in the attempt record,
  the journal and the decision log, not in a separate section of the run
  report; follow-up collects no findings for it.
- The review may spend slightly beyond the task ceiling when the builder
  overshot, by at most the reserve.

## Alternatives considered

- **A separate review ceiling (`max_review_cost_usd`).** The HANDOFF
  offered it, but the task specified a share of the task ceiling.
- **A share of what is left per attempt.** Later attempts would reserve
  less and less, which is the failure this record fixes.
- **Raising run and chain ceilings for the review.** Those ceilings are
  promises about total spend; breaking them for a review would surprise the
  user more than an unreviewed task does.
- **Landing unreviewed work with no gates.** Then nothing would have
  verified it, which is worse than blocking it.
