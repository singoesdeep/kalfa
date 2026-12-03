# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Fix the defects found in the December 2026 code review of Kalfa: unenforced gate timeouts (R1), mis-parsed git status (R2), non-atomic run lock (R3), UTF-8 corruption at chunk boundaries (R4), a result-less claude run scored as a free success (R5), and documentation and packaging errors (R6).

**Run:** `20261203-124337` · branch `kalfa/20261203-124337` · started 2026-12-03T09:43:38.192Z
**Status:** in progress

0/6 done · 6 pending · $0.0000

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[ ]` R1: Enforce gate timeouts: kill the process tree and settle on exit | pending | 0 | — | — |
| 2 | `[ ]` R2: Parse git status correctly (leading status column, quoted paths) | pending | 0 | — | — |
| 3 | `[ ]` R3: Take the run lock with an exclusive create | pending | 0 | — | — |
| 4 | `[ ]` R4: Decode child output as UTF-8 across chunk boundaries | pending | 0 | — | — |
| 5 | `[ ]` R5: A claude run with no result object is aborted, with unknown cost | pending | 0 | — | — |
| 6 | `[ ]` R6: Correct the safety wording, typos and package contents | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261203-124337` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
