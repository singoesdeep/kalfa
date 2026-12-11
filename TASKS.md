# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Make the Go test suite fast enough to be a cheap gate: go test -p 4 ./... under 3 minutes on the Windows development machine, without weakening any test.

**Run:** `20261211-180704` · branch `kalfa/20261211-180704` · started 2026-12-11T15:07:05.961Z
**Status:** in progress

2/5 done · 1 running · 2 pending · $9.7628

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Make internal/cli tests fast | done | 1 | `f20777e6` | $5.8193 |
| 2 | `[x]` T2: Make internal/queue tests fast | done | 1 | `45b9a5df` | $3.9435 |
| 3 | `[~]` T3: Make internal/runner tests fast | running | 0 | — | $0.0000 |
| 4 | `[ ]` T4: Make internal/e2e, internal/auto and internal/git tests fast | pending | 0 | — | — |
| 5 | `[ ]` T5: Check the whole suite stays fast | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261211-180704` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
