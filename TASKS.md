# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Port parallel lanes to the Go runner: policy.parallel above 1 runs independent tasks at once, each in its own worktree, landing on the run branch, with the gate slots, CPU share, memory and CPU admission and machine sampling of ADRs 0312-0314 wired in, so the parallel 3 acceptance run of docs/HANDOFF.md H3c can be done.

**Run:** `20261213-145109` · branch `kalfa/20261213-145109` · started 2026-12-13T11:51:10.252Z
**Status:** in progress

1/3 done · 1 running · 1 pending · $6.7908

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` L1: Port the lane host (lanes.ts) to internal/runner/lanes.go | done | 1 | `5feec5f4` | $6.7908 |
| 2 | `[~]` L2: Run tasks in lanes and land them: Runner.Run with parallel above 1 | running | 0 | — | $0.0000 |
| 3 | `[ ]` L3: Parallel runs in status, validate and the docs | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261213-145109` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
