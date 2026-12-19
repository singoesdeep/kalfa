# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Kalfa processes on one machine coordinate their heavy gates: a machine-wide gate slot shared across repositories, and heavy gates wait for memory even at parallel 1.

**Run:** `20261219-131514` · branch `kalfa/20261219-131514` · started 2026-12-19T10:15:15.678Z
**Status:** in progress

0/2 done · 1 running · 1 pending · $0.0000+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[~]` M1: A machine-wide gate slot shared by every Kalfa process of the user | running | 1 | — | $0.0000 |
| 2 | `[ ]` M2: Heavy gates wait for memory at parallel 1 too, with a bounded wait | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261219-131514` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
