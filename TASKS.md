# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the 5 open review finding(s) of run 20261207-082935 (round 5).

**Run:** `20261207-091207` · branch `kalfa/20261207-091207` · started 2026-12-07T06:12:08.387Z
**Status:** in progress

2/4 done · 1 running · 1 pending · ~$1.6301

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` F5.1: Review findings in src/auto (1) | done | 1 | `9757ef02` | $0.8981 |
| 2 | `[x]` F5.2: Review findings in src/followup (1) | done | 1 | `c8aaabe0` | $0.7321 |
| 3 | `[~]` F5.3: Review findings in src/panel (2) | running | 0 | — | $0.0000 |
| 4 | `[ ]` F5.4: Review findings in tests (1) | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### F5.1: Review findings in src/auto (1)

- `tests/auto.test.ts`

`git show 9757ef02`

### F5.2: Review findings in src/followup (1)

- `tests/followup.test.ts`

`git show c8aaabe0`

### F5.3: Review findings in src/panel (2)

- `tests/panel-ui-history.test.ts`

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261207-091207` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
