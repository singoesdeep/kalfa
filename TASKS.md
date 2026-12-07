# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the 9 open review finding(s) of run 20261207-055613 (round 3).

**Run:** `20261207-072609` · branch `kalfa/20261207-072609` · started 2026-12-07T04:26:09.905Z
**Status:** in progress

4/6 done · 1 running · 1 pending · ~$6.9632

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` F3.1: Review findings in src/agents (1) | done | 1 | `c4b2a2ee` | $0.7453 |
| 2 | `[x]` F3.2: Review findings in src/auto (2) | done | 1 | `3f196efe` | $2.3259 |
| 3 | `[x]` F3.3: Review findings in src/followup (2) | done | 1 | `4d4f4059` | $2.8936 |
| 4 | `[x]` F3.4: Review findings in src/journal (1) | done | 1 | `d74a8aa8` | $0.9984 |
| 5 | `[~]` F3.5: Review findings in src/panel (2) | running | 0 | — | $0.0000 |
| 6 | `[ ]` F3.6: Review findings in tests (1) | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### F3.1: Review findings in src/agents (1)

- `tests/provider-unavailable.test.ts`

`git show c4b2a2ee`

### F3.2: Review findings in src/auto (2)

- `tests/auto.test.ts`

`git show 3f196efe`

### F3.3: Review findings in src/followup (2)

- `tests/followup.test.ts`

`git show 4d4f4059`

### F3.4: Review findings in src/journal (1)

- `tests/journal-redact.test.ts`

`git show d74a8aa8`

### F3.5: Review findings in src/panel (2)

- `tests/panel-ui-history.test.ts`

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261207-072609` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
