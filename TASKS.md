# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Make Kalfa run overnight without waiting for anyone: a provider outage pauses or stops a run instead of blocking its tasks, follow-up tasks are split to a finishable size, and `kalfa auto` chains a run and its follow-up rounds on stacked branches until the work converges or a limit stops it, then writes a report. Specified in docs/AUTOPILOT.md.

**Run:** `20261205-222731` · branch `kalfa/20261205-222731` · started 2026-12-05T19:27:31.572Z
**Status:** in progress

0/6 done · 6 pending · $0.0000

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[ ]` A0: Provider failures pause or stop the run instead of blocking tasks | pending | 0 | — | — |
| 2 | `[ ]` A1: Split large follow-up areas into tasks of at most followup_max_findings_per_task findings | pending | 0 | — | — |
| 3 | `[ ]` A2: Autopilot engine in src/auto: the run, follow-up, next-run loop with stop rules, chain state, resume and report | pending | 0 | — | — |
| 4 | `[ ]` A3: The `kalfa auto` command, status integration and README command row | pending | 0 | — | — |
| 5 | `[ ]` A4: Panel: run the autopilot from the command catalog and show the chain in the Run view | pending | 0 | — | — |
| 6 | `[ ]` A5: Document the autopilot and provider-failure handling | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261205-222731` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
