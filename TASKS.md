# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Add task kinds with output paths, probed agent capabilities, the command provider, criteria required on non-build tasks, a per-criterion review that fails closed, and reports that say reviewed, not tested (docs/BEYOND-TESTS.md B1, B2, B3 and B5; asset pixel checks B4, planner support B6, the citation gate and kalfa snap are left out).

**Run:** `20261225-162010` · branch `kalfa/20261225-162010` · started 2026-12-25T13:20:10.850Z
**Status:** in progress

7/8 done · 1 running · $61.2945

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Plan: kind, output, criteria and their validation rules | done | 1 | `1e53184d` | $6.2186 |
| 2 | `[x]` T2: Config and invoker: provider command, agents.artist, agents.researcher, capabilities | done | 1 | `587d44cc` | $7.9314 |
| 3 | `[x]` T3: Capability probes and their rows in kalfa doctor | done | 1 | `c81ed364` | $7.8411 |
| 4 | `[x]` T4: Routing by kind, and validate and run reject a missing capability | done | 1 | `b45c195a` | $8.2615 |
| 5 | `[x]` T5: Per-criterion review and the prompts for non-build tasks, as pure functions | done | 1 | `e5d8e7e6` | $7.9126 |
| 6 | `[x]` T6: Runner: carry out non-build tasks, confined to their output and never landed unreviewed | done | 1 | `63d0d73f` | $18.0195 |
| 7 | `[x]` T7: Reports: reviewed, not tested in the board, status, REPORT.md and the run summary | done | 1 | `40ea91f1` | $5.1098 |
| 8 | `[~]` T8: Panel: criteria, verdicts and products with inline images | running | 0 | — | $0.0000 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### T8: Panel: criteria, verdicts and products with inline images

- `internal/panelui/testdata/products.test.mjs`

(not committed — the work is in the stash)


## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
