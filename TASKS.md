# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Make Kalfa run overnight without waiting for anyone: a provider outage pauses or stops a run instead of blocking its tasks, follow-up tasks are split to a finishable size, and `kalfa auto` chains a run and its follow-up rounds on stacked branches until the work converges or a limit stops it, then writes a report. Specified in docs/AUTOPILOT.md.

**Run:** `20261205-222731` · branch `kalfa/20261205-222731` · started 2026-12-05T19:27:31.572Z
**Finished:** 2026-12-05T20:18:30.746Z

2/6 done · 1 blocked · 3 skipped · ~$4.4303

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` A0: Provider failures pause or stop the run instead of blocking tasks | done | 1 | `8c932172` | $1.0666 |
| 2 | `[x]` A1: Split large follow-up areas into tasks of at most followup_max_findings_per_task findings | done | 1 | `9ee8ef33` | $0.3447 |
| 3 | `[!]` A2: Autopilot engine in src/auto: the run, follow-up, next-run loop with stop rules, chain state, resume and report | blocked | 3 | — | $3.0190 |
| 4 | `[-]` A3: The `kalfa auto` command, status integration and README command row | skipped | 0 | — | $0.0000 |
| 5 | `[-]` A4: Panel: run the autopilot from the command catalog and show the chain in the Run view | skipped | 0 | — | $0.0000 |
| 6 | `[-]` A5: Document the autopilot and provider-failure handling | skipped | 0 | — | $0.0000 |

## Plan revised

A task blocked and the planner was consulted to revise what had not run yet.
Done tasks were never touched. Each change and its stated reason:

### Replanning after A2 failed

the planner did not produce a valid revision in 3 tries. Last problems:

Its dependents were skipped, as they would have been without replanning. $0.0000


## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### A0: Provider failures pause or stop the run instead of blocking tasks

- `tests/provider-unavailable.test.ts`

`git show 8c932172`

### A1: Split large follow-up areas into tasks of at most followup_max_findings_per_task findings

- `tests/followup.test.ts`

`git show 9ee8ef33`

### A2: Autopilot engine in src/auto: the run, follow-up, next-run loop with stop rules, chain state, resume and report

- `tests/auto.test.ts`

(not landed — the work is on `kalfa/20261205-222731--A2-blocked`)


## Needs you

### A2: Autopilot engine in src/auto: the run, follow-up, next-run loop with stop rules, chain state, resume and report

- **Status:** blocked
- **Reason:** reviewer not converging: gates passed on all 3 attempts, and each review blocked on new findings (1, 1, 1), none repeated from an earlier attempt
- **Last attempt:** 1 blocking review finding
- **Decisions recorded:** 5 — its own account of why, on the branch below
- **Abandoned work:** committed to branch `kalfa/20261205-222731--A2-blocked` — `git log -p kalfa/20261205-222731..kalfa/20261205-222731--A2-blocked` to read it, `git cherry-pick kalfa/20261205-222731..kalfa/20261205-222731--A2-blocked` to bring it over

### A3: The `kalfa auto` command, status integration and README command row

- **Status:** skipped
- **Reason:** dependencies not satisfied: A2

### A4: Panel: run the autopilot from the command catalog and show the chain in the Run view

- **Status:** skipped
- **Reason:** dependencies not satisfied: A3

### A5: Document the autopilot and provider-failure handling

- **Status:** skipped
- **Reason:** dependencies not satisfied: A3


## Next

- `kalfa run --run-id 20261205-222731` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
