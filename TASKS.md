# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** UI work part A (docs/VISUAL.md V1 and V4 only): gates declare outputs that are copied into the attempt's artifacts with caps, a missing-output failure and worktree cleanup, and gates can run against a live server started by serve on a per-gate {port} and killed with the gate.

**Run:** `20261225-135017` · branch `kalfa/20261225-135017` · started 2026-12-25T10:50:18.253Z
**Finished:** 2026-12-25T13:09:51.511Z

7/7 done · $30.7499

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Config: a gate accepts outputs, max_output_files and max_output_mb | done | 1 | `4acc3c66` | $2.1229 |
| 2 | `[x]` T2: Gates: collect declared outputs, fail when missing, clean the worktree | done | 1 | `294c864e` | $6.0309 |
| 3 | `[x]` T3: Runner: save gate outputs in the attempt's artifacts, record and journal them | done | 1 | `0a4e0a8e` | $6.9819 |
| 4 | `[x]` T4: kalfa status and the panel list each attempt's outputs | done | 1 | `fb8bed9d` | $3.8724 |
| 5 | `[x]` T5: Config: a gate accepts serve | done | 1 | `f74b1bc1` | $0.6946 |
| 6 | `[x]` T6: Gates: start the server, wait until it is ready, kill it with the gate | done | 1 | `b6cbb320` | $6.3796 |
| 7 | `[x]` T7: Runner and panel: keep serve.log in the artifacts and document serve | done | 1 | `85549cc6` | $4.6676 |

## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
