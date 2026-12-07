# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the 18 open review finding(s) of run 20261206-001551 (round 1).

**Run:** `20261206-153903` · branch `kalfa/20261206-153903` · started 2026-12-06T12:39:03.602Z
**Status:** in progress

7/9 done · 1 running · 1 pending · ~$19.6803+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` F1.1: Review findings in scripts (1) | done | 1 | `609c55c7` | $0.6286 |
| 2 | `[x]` F1.2: Review findings in src/agents (1) | done | 1 | `cb78c6be` | $1.8218 |
| 3 | `[x]` F1.3: Review findings in src/auto (2) | done | 2 | `c352f927` | $1.2802 |
| 4 | `[x]` F1.4: Review findings in src/cli (1) | done | 1 | `678255be` | $0.7463 |
| 5 | `[x]` F1.5: Review findings in src/followup (3) | done | 1 | `732c30fa` | $5.0781 |
| 6 | `[x]` F1.6: Review findings in src/journal (2) | done | 1 | `9529c810` | $3.4852 |
| 7 | `[x]` F1.7: Review findings in src/panel (4) | done | 1 | `67e0b510` | $6.6402 |
| 8 | `[~]` F1.8: Review findings in src/runner (1) | running | 0 | — | $0.0000 |
| 9 | `[ ]` F1.9: Review findings in tests (3) | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### F1.1: Review findings in scripts (1)

- `tests/panel-server.test.ts`

`git show 609c55c7`

### F1.2: Review findings in src/agents (1)

- `tests/provider-unavailable.test.ts`

`git show cb78c6be`

### F1.3: Review findings in src/auto (2)

- `tests/auto.test.ts`
- `tests/stop.test.ts`

`git show c352f927`

### F1.4: Review findings in src/cli (1)

- `tests/auto-cli.test.ts`

`git show 678255be`

### F1.5: Review findings in src/followup (3)

- `tests/followup.test.ts`

`git show 732c30fa`

### F1.6: Review findings in src/journal (2)

- `tests/journal-redact.test.ts`

`git show 9529c810`

### F1.7: Review findings in src/panel (4)

- `tests/panel-data.test.ts`
- `tests/panel-ui-history.test.ts`
- `tests/panel-ui-live.test.ts`

`git show 67e0b510`

### F1.8: Review findings in src/runner (1)

- `tests/stop.test.ts`

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261206-153903` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
