# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Port G4 of docs/GOPORT.md to Go: internal/notify, internal/gc, internal/followup, internal/planning (plan and spec generation), internal/queue, internal/auto and internal/doctor, each with its TypeScript tests. The plan has 16 tasks instead of 3-12 because each one must fit a single 45-minute builder attempt; G4 already sits between G3 and G5 in the queue, so it is not split into more goals.

**Run:** `20261209-041334` · branch `kalfa/20261209-041334` · started 2026-12-09T01:13:35.556Z
**Status:** in progress

14/16 done · 1 running · 1 pending · $127.6196+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

Up to 3 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: internal/notify: port src/cli/notify.ts (the notify hook) | done | 1 | `1144da7d` | $3.8098 |
| 2 | `[x]` T2: internal/gc: planGc, applyGc, collectGarbage, formatBytes, plus runner.TasksRootFor | done | 1 | `f2685cad` | $9.6683 |
| 3 | `[x]` T3: internal/gc: the body of kalfa gc (runGc) with its tests and a formatBytes parity golden | done | 6 | `3b3664bc` | $11.5179 |
| 4 | `[x]` T4: internal/followup: ledger merging and collecting a run's findings | done | 1 | `509e6909` | $9.8615 |
| 5 | `[x]` T5: internal/followup: building the follow-up plan, the findings doc and the trend, with parity goldens | done | 6 | `999360c5` | $16.6091 |
| 6 | `[x]` T6: internal/followup: followup() itself and the rest of tests/followup.test.ts | done | 1 | `1e47585e` | $8.4859 |
| 7 | `[x]` T7: internal/planning: the interview and plan generation (rest of src/plan/generate.ts) | done | 2 | `ecc350af` | $7.4363 |
| 8 | `[x]` T8: internal/planning: spec generation (specPrompt, validateSpec, generateSpec, writeSpec) | done | 5 | `9fe7c4f0` | $14.7570 |
| 9 | `[x]` T9: internal/queue: planGoal (planning one queued goal) | done | 1 | `5d8f5f61` | $4.2512 |
| 10 | `[x]` T10: internal/auto: stop requests and acknowledgements (auto/stop.ts) and REPORT.md (auto/report.ts) | done | 1 | `9daa38cc` | $3.0167 |
| 11 | `[x]` T11: internal/auto: runAutopilot (all of src/auto/index.ts) with the non-resume autopilot tests | done | 1 | `4b387a45` | $13.3691 |
| 12 | `[x]` T12: internal/auto: port the autopilot resume tests and fix what they expose | done | 1 | `ff7ade04` | $9.4420 |
| 13 | `[x]` T13: internal/queue: runQueue and the queue report, with the first half of the engine tests | done | 1 | `e6ba869c` | $11.5246 |
| 14 | `[x]` T14: internal/queue: the rest of the queue engine tests (planning-path safety, resume, budgets, gc) | done | 1 | `bd154575` | $3.8702 |
| 15 | `[~]` T15: internal/doctor: headToken, resolveExecutable, probeCli, sameVendorWarning, report types and renderReport | running | 0 | — | $0.0000 |
| 16 | `[ ]` T16: internal/doctor: runDoctor with its tests and the doctor-and-planner cases | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261209-041334` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
