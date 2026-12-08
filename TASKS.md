# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the 19 open review finding(s) of run 20261207-110428 (round 1).

**Run:** `20261208-123741` · branch `kalfa/20261208-123741` · started 2026-12-08T09:37:41.857Z
**Status:** in progress

6/8 done · 1 running · 1 pending · $17.4618

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` F1.1: Review findings in the repository root (2) | done | 1 | `f9c4a73c` | $0.9081 |
| 2 | `[x]` F1.2: Review findings in src/auto (2) | done | 1 | `7c562bc4` | $1.6865 |
| 3 | `[x]` F1.3: Review findings in src/cli (5) | done | 1 | `4480f3c7` | $5.4370 |
| 4 | `[x]` F1.4: Review findings in src/gc (2) | done | 1 | `fceeeebb` | $2.3183 |
| 5 | `[x]` F1.5: Review findings in src/plan (1) | done | 1 | `bbbd14d9` | $1.2467 |
| 6 | `[x]` F1.6: Review findings in src/queue (5) | done | 1 | `e58182b5` | $5.8653 |
| 7 | `[~]` F1.7: Review findings in src/runner (1) | running | 0 | — | $0.0000 |
| 8 | `[ ]` F1.8: Review findings in tests (1) | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### F1.1: Review findings in the repository root (2)

- `tests/operator-docs.test.ts`

`git show f9c4a73c`

### F1.2: Review findings in src/auto (2)

- `tests/auto.test.ts`

`git show 7c562bc4`

### F1.3: Review findings in src/cli (5)

- `tests/queue-file.test.ts`

`git show 4480f3c7`

### F1.4: Review findings in src/gc (2)

- `tests/gc.test.ts`

`git show fceeeebb`

### F1.5: Review findings in src/plan (1)

- `tests/planner-config.test.ts`

`git show bbbd14d9`

### F1.6: Review findings in src/queue (5)

- `tests/queue-engine.test.ts`
- `tests/queue-file.test.ts`
- `tests/queue-plan-goal.test.ts`

`git show e58182b5`

### F1.7: Review findings in src/runner (1)

- `tests/replan.test.ts`

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261208-123741` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
