# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the 11 open review finding(s) of run 20261203-134720 (round 2).

**Run:** `20261203-152826` · branch `kalfa/20261203-152826` · started 2026-12-03T12:28:26.504Z
**Status:** in progress

2/3 done · 1 pending · ~$2.1770

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` F2.1: Review findings in the repository root (2) | done | 1 | `4c55d071` | $1.1873 |
| 2 | `[x]` F2.2: Review findings in src/state (2) | done | 1 | `f78dda27` | $0.9897 |
| 3 | `[ ]` F2.3: Review findings in tests (7) | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### F2.1: Review findings in the repository root (2)

- `tests/operator-docs.test.ts`
- `tests/runner.test.ts`

`git show 4c55d071`

### F2.2: Review findings in src/state (2)

- `tests/git-status.test.ts`
- `tests/lock-partial-write.test.ts`
- `tests/statedir.test.ts`

`git show f78dda27`


## No decisions were recorded

2 task(s) completed and none produced a decision record.
That is the right outcome if the spec left nothing open. If it did leave
something open, the assumption was made anyway and is now only visible in
the diff.


## Next

- `kalfa run --run-id 20261203-152826` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
