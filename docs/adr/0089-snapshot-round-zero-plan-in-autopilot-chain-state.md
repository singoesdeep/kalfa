# 0089. Snapshot round zero's plan in the autopilot chain state

- **Status:** superseded by 0099
- **Task:** F1.3
- **Reversal cost:** moderate

## Context
Finding 20261206-001551:E1.2:1. On resume, `executeRound` in `src/auto/index.ts` reloaded round zero's plan
from `chain.planPath` in the current checkout. A separate run between the interruption and the resume can
leave a different plan at that path. Resume then ran the other plan on the archived branch and reported
convergence while the original tasks stayed unfinished. Later rounds already read their plan from the round's
start point (`git.showHeadAt`), so only round zero was affected. Chains saved before this change carry no
copy of the plan.

## Decision
`ChainState` (`src/auto/state.ts`) gains an optional `plan` field. When a chain starts, `runAutopilot`
saves the validated plan returned by `loadPlan` there. `initialPlan` in `src/auto/index.ts` resolves round
zero's plan as follows:
- `chain.plan`, when present, is parsed with `PlanSchema` and used.
- Otherwise (a legacy chain), if round zero already has saved run state (the current run record or an
  archived state for `round.runId`), it throws before any task runs. The error names
  `kalfa run --run-id <id>` as the way to continue once the original plan is restored.
- Otherwise the round never started, so loading `planPath` is still correct.

## Consequences
Resume no longer depends on what the working tree holds at `planPath`. Each chain file now stores a copy of
the plan, so it grows by the size of the plan. A legacy chain that was interrupted mid-round can no longer be
resumed with `kalfa auto --resume`. It stops with an explanation instead of guessing, and the operator has to
restore the plan by hand. Edits made to the plan file after a chain starts are ignored for round zero.

## Alternatives considered
- Reading the plan from the round's branch at `round.startPoint`: round zero's plan is not committed at
  that point (the plan file may be uncommitted), so this source is not reliable.
- Hashing the plan and refusing to resume on a mismatch: this detects the problem but still cannot run the
  original tasks, and a snapshot costs about the same.
- Falling back silently to `planPath` for legacy chains: this is the bug the finding describes.
