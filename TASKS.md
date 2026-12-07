# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the 15 open review finding(s) of run 20261206-153903 (round 2).

**Run:** `20261207-055613` · branch `kalfa/20261207-055613` · started 2026-12-07T02:56:13.806Z
**Status:** in progress

6/8 done · 1 running · 1 pending · ~$16.5178

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` F2.1: Review findings in scripts (2) | done | 1 | `f4fc646f` | $2.5473 |
| 2 | `[x]` F2.2: Review findings in src/agents (1) | done | 1 | `c868f8a5` | $1.7321 |
| 3 | `[x]` F2.3: Review findings in src/auto (4) | done | 1 | `27cd9489` | $4.6812 |
| 4 | `[x]` F2.4: Review findings in src/cli (1) | done | 1 | `6d15334b` | $2.9384 |
| 5 | `[x]` F2.5: Review findings in src/followup (2) | done | 1 | `e728f136` | $3.5400 |
| 6 | `[x]` F2.6: Review findings in src/journal (2) | done | 1 | `639cea93` | $1.0788 |
| 7 | `[~]` F2.7: Review findings in src/panel (2) | running | 0 | — | $0.0000 |
| 8 | `[ ]` F2.8: Review findings in tests (1) | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### F2.1: Review findings in scripts (2)

- `tests/panel-server.test.ts`

`git show f4fc646f`

### F2.2: Review findings in src/agents (1)

- `tests/provider-unavailable.test.ts`

`git show c868f8a5`

### F2.3: Review findings in src/auto (4)

- `tests/auto.test.ts`
- `tests/panel-data.test.ts`

`git show 27cd9489`

### F2.4: Review findings in src/cli (1)

- `tests/auto-cli.test.ts`

`git show 6d15334b`

### F2.5: Review findings in src/followup (2)

- `tests/followup.test.ts`

`git show e728f136`

### F2.6: Review findings in src/journal (2)

- `tests/journal-redact.test.ts`

`git show 639cea93`

### F2.7: Review findings in src/panel (2)

- `tests/panel-ui-history.test.ts`

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261207-055613` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
