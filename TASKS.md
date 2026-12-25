# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** UI work part A (docs/VISUAL.md V1 and V4 only): gates declare outputs that are copied into the attempt's artifacts with caps, a missing-output failure and worktree cleanup, and gates can run against a live server started by serve on a per-gate {port} and killed with the gate.

**Run:** `20261225-135017` · branch `kalfa/20261225-135017` · started 2026-12-25T10:50:18.253Z
**Status:** in progress

5/7 done · 1 running · 1 pending · $19.7027

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Config: a gate accepts outputs, max_output_files and max_output_mb | done | 1 | `4acc3c66` | $2.1229 |
| 2 | `[x]` T2: Gates: collect declared outputs, fail when missing, clean the worktree | done | 1 | `294c864e` | $6.0309 |
| 3 | `[x]` T3: Runner: save gate outputs in the attempt's artifacts, record and journal them | done | 1 | `0a4e0a8e` | $6.9819 |
| 4 | `[x]` T4: kalfa status and the panel list each attempt's outputs | done | 1 | `fb8bed9d` | $3.8724 |
| 5 | `[x]` T5: Config: a gate accepts serve | done | 1 | `f74b1bc1` | $0.6946 |
| 6 | `[~]` T6: Gates: start the server, wait until it is ready, kill it with the gate | running | 0 | — | $0.0000 |
| 7 | `[ ]` T7: Runner and panel: keep serve.log in the artifacts and document serve | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261225-135017` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
