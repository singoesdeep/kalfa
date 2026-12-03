# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Fix the defects found in the December 2026 code review of Kalfa: unenforced gate timeouts (R1), mis-parsed git status (R2), non-atomic run lock (R3), UTF-8 corruption at chunk boundaries (R4), a result-less claude run scored as a free success (R5), and documentation and packaging errors (R6).

**Run:** `20261203-124337` · branch `kalfa/20261203-124337` · started 2026-12-03T09:43:38.192Z
**Status:** in progress

4/6 done · 1 running · 1 pending · ~$8.6963

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` R1: Enforce gate timeouts: kill the process tree and settle on exit | done | 1 | `10d765f0` | $2.5360 |
| 2 | `[x]` R2: Parse git status correctly (leading status column, quoted paths) | done | 1 | `73c9b4a3` | $2.2239 |
| 3 | `[x]` R3: Take the run lock with an exclusive create | done | 1 | `65e76eb8` | $2.0381 |
| 4 | `[x]` R4: Decode child output as UTF-8 across chunk boundaries | done | 1 | `2c43451c` | $1.8983 |
| 5 | `[ ]` R5: A claude run with no result object is aborted, with unknown cost | pending | 0 | — | — |
| 6 | `[~]` R6: Correct the safety wording, typos and package contents | running | 0 | — | $0.0000 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### R1: Enforce gate timeouts: kill the process tree and settle on exit

- `tests/gates.test.ts`

`git show 10d765f0`

### R2: Parse git status correctly (leading status column, quoted paths)

- `tests/git-status.test.ts`

`git show 73c9b4a3`

### R3: Take the run lock with an exclusive create

- `tests/lock-exclusive.test.ts`

`git show 65e76eb8`

### R4: Decode child output as UTF-8 across chunk boundaries

- `tests/gates.test.ts`
- `tests/notify.test.ts`
- `tests/provider.test.ts`

`git show 2c43451c`

### R6: Correct the safety wording, typos and package contents

- `tests/operator-docs.test.ts`

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261203-124337` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
