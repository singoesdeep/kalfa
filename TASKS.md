# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Port parallel lanes to the Go runner: policy.parallel above 1 runs independent tasks at once, each in its own worktree, landing on the run branch, with the gate slots, CPU share, memory and CPU admission and machine sampling of ADRs 0312-0314 wired in, so the parallel 3 acceptance run of docs/HANDOFF.md H3c can be done.

**Run:** `20261213-145109` · branch `kalfa/20261213-145109` · started 2026-12-13T11:51:10.252Z
**Finished:** 2026-12-13T14:05:46.384Z

3/3 done · $19.5617+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` L1: Port the lane host (lanes.ts) to internal/runner/lanes.go | done | 1 | `5feec5f4` | $6.7908 |
| 2 | `[x]` L2: Run tasks in lanes and land them: Runner.Run with parallel above 1 | done | 2 | `af682834` | $6.0445 |
| 3 | `[x]` L3: Parallel runs in status, validate and the docs | done | 1 | `72a0257d` | $6.7263 |

## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
