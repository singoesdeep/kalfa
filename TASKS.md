# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Kalfa looks at the user interfaces it builds: reviewers open the screenshots gates produce, builders screenshot their own work, `kalfa snap` takes a screenshot with a headless Chromium-family browser, `kalfa doctor` reports that browser, and planning, `kalfa validate` and `kalfa init` know about screenshot gates (docs/VISUAL.md V2, V3 and V5, as the design kind of docs/BEYOND-TESTS.md).

**Run:** `20261226-044105` · branch `kalfa/20261226-044105` · started 2026-12-26T01:41:06.550Z
**Status:** in progress

1/8 done · 1 running · 6 pending · $3.2268

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Criteria review: name each screenshot's gate and page, ask for visible breakage, cap codex at 10 images | done | 1 | `455ee255` | $3.2268 |
| 2 | `[~]` T2: Diff review: a build task's reviewer opens the screenshots its gates produced | running | 0 | — | $0.0000 |
| 3 | `[ ]` T3: The builder is told how to take and look at its own screenshots | pending | 0 | — | — |
| 4 | `[ ]` T4: internal/browser: find a Chromium-family browser and take a headless screenshot | pending | 0 | — | — |
| 5 | `[ ]` T5: The `kalfa snap` command, its goldens and the guide | pending | 0 | — | — |
| 6 | `[ ]` T6: `kalfa doctor` reports the browser `kalfa snap` would use | pending | 0 | — | — |
| 7 | `[ ]` T7: Planning asks for tasks judged on screen, and `kalfa validate` warns about a design without a screenshot gate | pending | 0 | — | — |
| 8 | `[ ]` T8: `kalfa init` detects a frontend and writes a commented screenshot gate | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261226-044105` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
