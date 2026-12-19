# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Kalfa processes on one machine coordinate their heavy gates: a machine-wide gate slot shared across repositories, and heavy gates wait for memory even at parallel 1.

**Run:** `20261219-131514` · branch `kalfa/20261219-131514` · started 2026-12-19T10:15:15.678Z
**Finished:** 2026-12-19T12:58:54.994Z

2/2 done · $11.7288+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` M1: A machine-wide gate slot shared by every Kalfa process of the user | done | 3 | `76a38d11` | $4.2256 |
| 2 | `[x]` M2: Heavy gates wait for memory at parallel 1 too, with a bounded wait | done | 2 | `de6dbde9` | $7.5032 |

## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
