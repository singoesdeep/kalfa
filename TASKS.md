# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Implement docs/QUEUE.md Q1-Q6 (configurable planner, a queue of goals run by kalfa auto --queue, kalfa gc, two autopilot fixes, four residual findings) and document it as Q4. The plan has 18 tasks, more than the usual 12, because the queue and the findings have to be split for each task to fit one builder attempt.

**Run:** `20261207-110428` · branch `kalfa/20261207-110428` · started 2026-12-07T08:04:28.749Z
**Status:** in progress

17/18 done · 1 running · ~$62.7422+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Q1: kalfa plan, kalfa spec and replanning use the configured agents.planner | done | 1 | `fa080db2` | $2.3599 |
| 2 | `[x]` T2: Q1: report planner provider failures as 'planner unavailable: <provider>: <message>' | done | 1 | `69be8d38` | $2.2447 |
| 3 | `[x]` T3: Q2: kalfa.queue.json schema and kalfa queue add/list/remove/skip | done | 1 | `fa0a189a` | $2.7830 |
| 4 | `[x]` T4: Q2: non-interactive planning of one queued goal | done | 1 | `d6f9512c` | $3.6731 |
| 5 | `[x]` T5: Q2 prerequisite: runAutopilot can start a chain from a given commit | done | 1 | `7032a9eb` | $0.9435 |
| 6 | `[x]` T6: Q2: queue engine for kalfa auto --queue, with stacking and --resume | done | 4 | `b990c17c` | $11.2777 |
| 7 | `[x]` T7: Q2: queue status, journal events, REPORT.md and the queue_end notify | done | 2 | `f333c46b` | $4.3336 |
| 8 | `[x]` T8: Q2: panel queue commands in the catalog, GET /api/queue and a Queue view | done | 1 | `71667bc0` | $8.5806 |
| 9 | `[x]` T9: Q3: kalfa gc (dry run by default; --keep, --older-than, --artifacts, --yes, --json) | done | 1 | `8fc3670f` | $6.8404 |
| 10 | `[x]` T10: Q3: isolation.gc defaults and automatic collection at chain end | done | 1 | `db50cf18` | $2.6841 |
| 11 | `[x]` T11: Q3 with Q2: gc protects unfinished queues and runs at queue end | done | 1 | `11bfdc61` | $5.0428 |
| 12 | `[x]` T12: Q5: autopilot reloads kalfa.yaml before each round | done | 1 | `fa857039` | $3.5587 |
| 13 | `[x]` T13: Q5: kalfa auto --resume prints a resume line, not a stale end line | done | 1 | `f8cb3991` | $3.4552 |
| 14 | `[x]` T14: Q6 finding F6.2: History keeps the landing logs of a killed runner | done | 1 | `20e59e9f` | $2.3122 |
| 15 | `[x]` T15: Q6 finding F6.3: the spaced-plan resume test must fail without its fixture fix | done | 1 | `b542f454` | $1.3528 |
| 16 | `[x]` T16: Q6 finding F1.5:3: no literal NUL bytes in src/followup/followup.ts | done | 1 | `ab9c9f30` | $0.6730 |
| 17 | `[x]` T17: Q6 finding F1.8:2: correct ADR 0096 on the stop acknowledgement TTL | done | 1 | `56540eec` | $0.6269 |
| 18 | `[~]` T18: Q4: README sections for the planner setting, the goal queue and kalfa gc | running | 0 | — | $0.0000 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### T1: Q1: kalfa plan, kalfa spec and replanning use the configured agents.planner

- `tests/planner-config.test.ts`

`git show fa080db2`

### T2: Q1: report planner provider failures as 'planner unavailable: <provider>: <message>'

- `tests/generate.test.ts`
- `tests/replan.test.ts`

`git show 69be8d38`

### T3: Q2: kalfa.queue.json schema and kalfa queue add/list/remove/skip

- `tests/panel-commands.test.ts`
- `tests/queue-file.test.ts`

`git show fa0a189a`

### T4: Q2: non-interactive planning of one queued goal

- `tests/queue-plan-goal.test.ts`

`git show d6f9512c`

### T5: Q2 prerequisite: runAutopilot can start a chain from a given commit

- `tests/auto.test.ts`

`git show 7032a9eb`

### T6: Q2: queue engine for kalfa auto --queue, with stacking and --resume

- `tests/queue-engine.test.ts`

`git show b990c17c`

### T7: Q2: queue status, journal events, REPORT.md and the queue_end notify

- `tests/status-liveness.test.ts`

`git show f333c46b`

### T8: Q2: panel queue commands in the catalog, GET /api/queue and a Queue view

- `tests/panel-commands.test.ts`
- `tests/panel-data.test.ts`
- `tests/panel-ui-static.test.ts`
- `tests/panel-ui-views.test.ts`

`git show 71667bc0`

### T9: Q3: kalfa gc (dry run by default; --keep, --older-than, --artifacts, --yes, --json)

- `tests/gc.test.ts`
- `tests/panel-commands.test.ts`

`git show 8fc3670f`

### T10: Q3: isolation.gc defaults and automatic collection at chain end

- `tests/auto.test.ts`
- `tests/gc.test.ts`

`git show db50cf18`

### T11: Q3 with Q2: gc protects unfinished queues and runs at queue end

- `tests/gc.test.ts`
- `tests/queue-engine.test.ts`

`git show 11bfdc61`

### T12: Q5: autopilot reloads kalfa.yaml before each round

- `tests/auto.test.ts`

`git show fa857039`

### T13: Q5: kalfa auto --resume prints a resume line, not a stale end line

- `tests/auto-cli.test.ts`
- `tests/auto.test.ts`

`git show f8cb3991`

### T14: Q6 finding F6.2: History keeps the landing logs of a killed runner

- `tests/panel-ui-history.test.ts`

`git show 20e59e9f`

### T15: Q6 finding F6.3: the spaced-plan resume test must fail without its fixture fix

- `tests/auto.test.ts`

`git show b542f454`

### T16: Q6 finding F1.5:3: no literal NUL bytes in src/followup/followup.ts

- `tests/source-text.test.ts`

`git show ab9c9f30`

### T18: Q4: README sections for the planner setting, the goal queue and kalfa gc

- `tests/operator-docs.test.ts`

(not committed — the work is in the stash)


## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
