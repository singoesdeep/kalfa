# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Kalfa looks at the user interfaces it builds: reviewers open the screenshots gates produce, builders screenshot their own work, `kalfa snap` takes a screenshot with a headless Chromium-family browser, `kalfa doctor` reports that browser, and planning, `kalfa validate` and `kalfa init` know about screenshot gates (docs/VISUAL.md V2, V3 and V5, as the design kind of docs/BEYOND-TESTS.md).

**Run:** `20261226-044105` · branch `kalfa/20261226-044105` · started 2026-12-26T01:41:06.550Z
**Finished:** 2026-12-26T04:16:06.377Z

8/8 done · $38.0629

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Criteria review: name each screenshot's gate and page, ask for visible breakage, cap codex at 10 images | done | 1 | `455ee255` | $3.2268 |
| 2 | `[x]` T2: Diff review: a build task's reviewer opens the screenshots its gates produced | done | 1 | `986a9f5e` | $7.3490 |
| 3 | `[x]` T3: The builder is told how to take and look at its own screenshots | done | 1 | `3b90c3e3` | $5.8640 |
| 4 | `[x]` T4: internal/browser: find a Chromium-family browser and take a headless screenshot | done | 1 | `8fb940d5` | $4.9357 |
| 5 | `[x]` T5: The `kalfa snap` command, its goldens and the guide | done | 1 | `29ae9af1` | $5.5129 |
| 6 | `[x]` T6: `kalfa doctor` reports the browser `kalfa snap` would use | done | 1 | `07748e1f` | $3.0219 |
| 7 | `[x]` T7: Planning asks for tasks judged on screen, and `kalfa validate` warns about a design without a screenshot gate | done | 1 | `e837e4ff` | $5.1162 |
| 8 | `[x]` T8: `kalfa init` detects a frontend and writes a commented screenshot gate | done | 1 | `3436b889` | $3.0364 |

## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
