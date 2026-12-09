# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Go port G3, part 1 of 2 (docs/GOPORT.md), the sequential runner. Ports internal/adr, internal/board, the runner's prerequisites (ArtifactStore, ProviderWait, replanning in a new internal/planning package) and the one-at-a-time internal/runner, with attempts, gates, evidence, setup, review, cost ceilings, replanning, provider stops and resume. Resume includes the run in tests/fixtures/state/interrupted-run.state.json, which the TypeScript runner wrote. The goal is split because it needs more than 12 tasks of 45 minutes or less. A follow-up goal G3b must port parallel lanes and landing: the rest of src/runner/lanes.ts; runLanes, laneCut, laneDiscard, laneLand, landingFailed and recoverInterruptedLanes in runner.ts; tests/parallel.test.ts; the parallel cases of tests/provider-unavailable.test.ts; the rewriteAdrReferences cases of tests/adr-renumber.test.ts; and the restoreTree cases of tests/git-status.test.ts. src/runner/stop.ts ('kalfa stop') is not in this plan because it imports src/auto/stop.ts, so it moves to G4 with internal/auto.

**Run:** `20261209-011002` · branch `kalfa/20261209-011002` · started 2026-12-08T22:10:02.859Z
**Status:** in progress

10/12 done · 2 pending · $87.8965

Up to 3 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: internal/adr: decision records, the index, worker instructions and renumbering, with parity goldens | done | 1 | `d2ee5cd3` | $7.1852 |
| 2 | `[x]` T2: Runner prerequisites: ArtifactStore in internal/state and ProviderWait in internal/agents | done | 1 | `0a277565` | $5.2432 |
| 3 | `[x]` T3: internal/planning: the pure half of src/plan/replan.ts, the generate.ts helpers it needs, and internal/spec.ReadSpec | done | 1 | `dc4a8454` | $11.2098 |
| 4 | `[x]` T4: internal/board: TASKS.md rendering, plain board, cost labels and caveats, with parity goldens | done | 2 | `8748fcf4` | $9.2593 |
| 5 | `[x]` T5: internal/runner workspace: worktree paths, run branch, prepare/remove worktree, uncommitted warnings, setup detection | done | 1 | `31ae524c` | $8.1218 |
| 6 | `[x]` T6: internal/runner: the Runner and the one-at-a-time loop (attempts, gates, commit per task, stash, skip, consecutive-block stop, resume) | done | 1 | `4f40eb69` | $12.7490 |
| 7 | `[x]` T7: internal/runner: per-attempt evidence (artifacts, phases, command events, decisions, diffs) and isolation.setup | done | 1 | `cb836544` | $9.9470 |
| 8 | `[x]` T8: internal/runner: the review step (reviewer, blocking findings, claim verification, second opinion, non-convergence, protected paths) | done | 1 | `0c883bd7` | $11.4887 |
| 9 | `[x]` T9: internal/runner: cost ceilings (run, task, chain), per-call budgets, cost quality, parentRunId | done | 1 | `699aa0a8` | $4.4965 |
| 10 | `[ ]` T10: internal/runner: worktree runs, provider stops and resume, including the run the TypeScript runner left interrupted | pending | 0 | — | — |
| 11 | `[x]` T11: Replanning after a block: requestRevision and replanAfterBlock in internal/planning, wired into the runner | done | 1 | `b8b89755` | $8.1961 |
| 12 | `[ ]` T12: Replanning limits and resuming a replanned run (activePlan), in place and in a worktree | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261209-011002` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
