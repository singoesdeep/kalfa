# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Make the Go `kalfa status` read a queue goal's plan from its plan commit and honour an explicit --plan, and make the Go `kalfa queue list` show the unfinished queue's goals with their real statuses (docs/HANDOFF.md H3b), each with a Go regression test and an ADR.

**Run:** `20261211-210829` · branch `kalfa/20261211-210829` · started 2026-12-11T18:08:31.554Z
**Status:** in progress

0/2 done · 1 running · 1 pending · $0.0000

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[~]` T1: kalfa status: read a queue goal's plan from its plan commit, and let an explicit --plan override | running | 0 | — | $0.0000 |
| 2 | `[ ]` T2: kalfa queue list: list the unfinished queue's goals from its saved state | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261211-210829` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
