# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Make the Go test suite fast enough to be a cheap gate: go test -p 4 ./... under 3 minutes on the Windows development machine, without weakening any test.

**Run:** `20261211-180704` · branch `kalfa/20261211-180704` · started 2026-12-11T15:07:05.961Z
**Finished:** 2026-12-11T17:54:24.422Z

5/5 done · $35.5903

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Make internal/cli tests fast | done | 1 | `f20777e6` | $5.8193 |
| 2 | `[x]` T2: Make internal/queue tests fast | done | 1 | `45b9a5df` | $3.9435 |
| 3 | `[x]` T3: Make internal/runner tests fast | done | 1 | `3d2c17b9` | $5.6536 |
| 4 | `[x]` T4: Make internal/e2e, internal/auto and internal/git tests fast | done | 2 | `a5f6b1c7` | $18.4980 |
| 5 | `[x]` T5: Check the whole suite stays fast | done | 1 | `df5f28f9` | $1.6759 |

## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
