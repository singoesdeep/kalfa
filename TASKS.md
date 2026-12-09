# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Port G4 of docs/GOPORT.md to Go: internal/notify, internal/gc, internal/followup, internal/planning (plan and spec generation), internal/queue, internal/auto and internal/doctor, each with its TypeScript tests. The plan has 16 tasks instead of 3-12 because each one must fit a single 45-minute builder attempt; G4 already sits between G3 and G5 in the queue, so it is not split into more goals.

**Run:** `20261209-041334` · branch `kalfa/20261209-041334` · started 2026-12-09T01:13:35.556Z
**Finished:** 2026-12-09T03:47:25.010Z

4/16 done · 1 blocked · 2 running · 9 pending · $47.5782+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

Up to 3 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: internal/notify: port src/cli/notify.ts (the notify hook) | done | 1 | `1144da7d` | $3.8098 |
| 2 | `[x]` T2: internal/gc: planGc, applyGc, collectGarbage, formatBytes, plus runner.TasksRootFor | done | 1 | `f2685cad` | $9.6683 |
| 3 | `[~]` T3: internal/gc: the body of kalfa gc (runGc) with its tests and a formatBytes parity golden | running | 3 | — | $3.6431 |
| 4 | `[x]` T4: internal/followup: ledger merging and collecting a run's findings | done | 1 | `509e6909` | $9.8615 |
| 5 | `[!]` T5: internal/followup: building the follow-up plan, the findings doc and the trend, with parity goldens | blocked | 3 | — | $9.2397 |
| 6 | `[ ]` T6: internal/followup: followup() itself and the rest of tests/followup.test.ts | pending | 0 | — | — |
| 7 | `[x]` T7: internal/planning: the interview and plan generation (rest of src/plan/generate.ts) | done | 2 | `ecc350af` | $7.4363 |
| 8 | `[~]` T8: internal/planning: spec generation (specPrompt, validateSpec, generateSpec, writeSpec) | running | 2 | — | $3.9196 |
| 9 | `[ ]` T9: internal/queue: planGoal (planning one queued goal) | pending | 0 | — | — |
| 10 | `[ ]` T10: internal/auto: stop requests and acknowledgements (auto/stop.ts) and REPORT.md (auto/report.ts) | pending | 0 | — | — |
| 11 | `[ ]` T11: internal/auto: runAutopilot (all of src/auto/index.ts) with the non-resume autopilot tests | pending | 0 | — | — |
| 12 | `[ ]` T12: internal/auto: port the autopilot resume tests and fix what they expose | pending | 0 | — | — |
| 13 | `[ ]` T13: internal/queue: runQueue and the queue report, with the first half of the engine tests | pending | 0 | — | — |
| 14 | `[ ]` T14: internal/queue: the rest of the queue engine tests (planning-path safety, resume, budgets, gc) | pending | 0 | — | — |
| 15 | `[ ]` T15: internal/doctor: headToken, resolveExecutable, probeCli, sameVendorWarning, report types and renderReport | pending | 0 | — | — |
| 16 | `[ ]` T16: internal/doctor: runDoctor with its tests and the doctor-and-planner cases | pending | 0 | — | — |

## Needs you

### T5: internal/followup: building the follow-up plan, the findings doc and the trend, with parity goldens

- **Status:** blocked
- **Reason:** no attempt passed verification in 3 attempts
- **Last attempt:** gate `go-test` failed
- **Decisions recorded:** 2 — its own account of why, on the branch below
- **Abandoned work:** committed to branch `kalfa/20261209-041334--T5-blocked` — `git log -p kalfa/20261209-041334..kalfa/20261209-041334--T5-blocked` to read it, `git cherry-pick kalfa/20261209-041334..kalfa/20261209-041334--T5-blocked` to bring it over


## Next

- `kalfa run --run-id 20261209-041334` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
