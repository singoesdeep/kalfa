# 0099. Recover a legacy chain's round-zero plan from revision zero, save every recovered plan, and keep the snapshot out of the panel

- **Status:** accepted
- **Task:** F2.3
- **Reversal cost:** moderate

## Context
This record supersedes ADR 0089. It responds to findings 20261206-153903:F1.3:1–4. ADR 0089 added a
round-zero plan snapshot (`ChainState.plan`) and decided that a legacy chain (one saved without a snapshot)
whose round zero already had run state must throw and point to `kalfa run --run-id <id>`. The review found
four problems with that:
1. A replanned round already holds its original plan: `writeRevision` in `src/plan/replan.ts` writes
   `.kalfa/runs/<runId>/plan.rev-0.json` from `host.plan`, the plan the run started with. The guard in
   `initialPlan` (`src/auto/index.ts`) threw before the runner could use that file and restore the active
   revision from `store.run.activePlan`.
2. The fallback for a legacy round that never started loaded `planPath` without saving it to the chain. If
   that resume was interrupted after `StateStore` wrote run state, the next resume hit the guard and refused.
3. The suggested `kalfa run --run-id` command does not restore an archived checkpoint. The CLI treats a run
   as a resume only when `.kalfa/state.json` holds that run id, and its `StateStore` is built without
   `restoreArchived`, which only `executeRound` passes. Following the message after an intervening run
   could rerun completed tasks from an empty record. For a current checkpoint started from a custom plan,
   the message also left out `--plan`.
4. `GET /api/auto` serialized the whole chain, snapshot included. That exposed custom plans from outside
   the repository, and kept serving them after the source plan was removed.

## Decision
`initialPlan` in `src/auto/index.ts` resolves round zero's plan in this order:
- If `chain.plan` is present, it is used (unchanged).
- If round zero has saved run state (the current record or `readAncestorState`) and
  `revisionPaths(.kalfa/runs/<runId>, 0).plan` exists, that file is validated with `loadRevision` and used.
  The runner then loads the active revision from `activePlan` as it does on any resume.
- If round zero has saved run state and there is no revision zero, the function throws. The message still
  begins with `autopilot chain <id> has no saved copy of its initial plan`. What follows depends on where
  the run's state lives:
  - **Current state:** restore the plan and run `kalfa run --run-id <id>`, adding `--plan <chain.planPath>`
    when that path is not `kalfa.plan.json` in the checkout.
  - **Archived state:** put the plan in the `"plan"` field of `.kalfa/auto/<chainId>.json` and run
    `kalfa auto --resume`, the only path that restores an archive.
- If round zero has no run state, `planPath` is loaded.

Whenever a plan is recovered (from revision zero or from `planPath`), it is assigned to `chain.plan` and
saved with `saveChain` before `executeRound` creates the `StateStore`.

`latestChain` in `src/panel/data/auto.ts` returns the chain without `plan`. The chain file on disk keeps it.

## Consequences
- A legacy chain interrupted after a replan resumes with `kalfa auto --resume`.
- A legacy chain resumed from before round zero stops depending on the plan file after its first resume.
- The archived-state recovery asks the operator to edit a state file by hand. Kalfa cannot verify that the
  plan they paste is the one the run started with, so the operator carries that responsibility.
- The current-state recovery runs the round outside autopilot. A later `kalfa auto --resume` is expected
  to treat the round as ended once the run journals its `run_end`. No test covers that hand-off: the new
  tests check only the message for this case.
- A `plan.rev-0.json` that exists but does not parse fails with `loadRevision`'s error. That error calls
  the file "the run's active plan", and the recovery instructions are not added to it.
- Panel consumers of `/api/auto` no longer get `plan`. No UI code read it, and the plan of the current run is
  still available from `/api/plan`.

## Alternatives considered
- Teaching `kalfa run --run-id` to restore archived state: this changes the run command's resume semantics
  for every run, not only autopilot rounds, which is out of scope for these findings.
- Allowing `kalfa auto --resume --plan <path>` for legacy chains: it reads better than editing JSON, but it
  removes a documented CLI conflict and adds a mode that only applies to chains from before ADR 0089. It
  could be added later without changing this record's resolution order.
- Stripping `plan` in `saveChain` or `readChainFile`: the snapshot is the resume state ADR 0089 exists for,
  so only the panel response drops it.
