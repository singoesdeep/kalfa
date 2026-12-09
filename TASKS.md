# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Go port G5 (docs/GOPORT.md): the cmd/kalfa CLI with every command, flag, help text and exit code (internal/cli), the panel HTTP API in internal/panel serving the embedded src/panel/ui, and the end-to-end parity suite against the TypeScript CLI. The plan has 19 tasks, more than the usual 12, because each task has to fit one 45-minute builder attempt. G5 still has to port src/config/init.ts, src/runner/stop.ts and src/cli/{status,watch,render,run-note,run-prose,auto,queue,gc}.ts, which earlier goals never ported, plus about 3,000 lines of panel server code and roughly 300 test cases. Splitting G5 into two queue goals would let the queue mark the CLI done while the panel and the parity suite were still missing.

**Run:** `20261209-233834` · branch `kalfa/20261209-233834` · started 2026-12-09T20:38:35.486Z
**Finished:** 2026-12-09T20:38:59.958Z

0/19 done · 1 blocked · 18 pending · $0.0000+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[!]` T1: internal/cli skeleton on cobra: the full command tree, commander-identical help, parse errors, --version, with parity goldens | blocked | 1 | — | $0.0000 |
| 2 | `[ ]` T2: CLI: contract, validate, doctor, followup, gc and queue add/list/remove/skip | pending | 0 | — | — |
| 3 | `[ ]` T3: kalfa init: starter files, templates and the init command | pending | 0 | — | — |
| 4 | `[ ]` T4: kalfa stop: port src/runner/stop.ts and the stop command | pending | 0 | — | — |
| 5 | `[ ]` T5: kalfa status (without --watch): port src/cli/status.ts | pending | 0 | — | — |
| 6 | `[ ]` T6: kalfa status --watch: port src/cli/watch.ts | pending | 0 | — | — |
| 7 | `[ ]` T7: Run output: the event renderer, run prose and the fresh-run note | pending | 0 | — | — |
| 8 | `[ ]` T8: kalfa run: preflight, lock, worktree, runner, notifications and exit codes | pending | 0 | — | — |
| 9 | `[ ]` T9: kalfa spec and kalfa plan: the planner commands and the interview | pending | 0 | — | — |
| 10 | `[ ]` T10: kalfa auto (including --queue): port src/cli/auto.ts | pending | 0 | — | — |
| 11 | `[ ]` T11: internal/panel foundation: route matching, HttpError, security rules and SSE | pending | 0 | — | — |
| 12 | `[ ]` T12: internal/panel server: admission rules, API dispatch, embedded static UI and ping | pending | 0 | — | — |
| 13 | `[ ]` T13: Panel read API, part 1: runs, artifacts and the journal (including the SSE stream) | pending | 0 | — | — |
| 14 | `[ ]` T14: Panel read API, part 2: overview, autopilot, queue, plan, config, doctor, contract, findings and docs | pending | 0 | — | — |
| 15 | `[ ]` T15: Panel command catalog: CATALOG, EXCLUDED, buildArgv and isDangerous | pending | 0 | — | — |
| 16 | `[ ]` T16: Panel jobs: JobManager and the /api/commands and /api/jobs routes | pending | 0 | — | — |
| 17 | `[ ]` T17: kalfa panel command: wiring the Go panel into the CLI | pending | 0 | — | — |
| 18 | `[ ]` T18: End-to-end parity harness: fake providers, the TypeScript golden generator and the Go comparison, with the first scenarios | pending | 0 | — | — |
| 19 | `[ ]` T19: End-to-end parity scenarios: blocked and resume, followup, queue, stop, watch, auto, plan and panel | pending | 0 | — | — |

## Needs you

### T1: internal/cli skeleton on cobra: the full command tree, commander-identical help, parse errors, --version, with parity goldens

- **Status:** blocked
- **Reason:** no attempt passed verification in 3 attempts
- **Last attempt:** the worker did not complete


## Next

- `kalfa run --run-id 20261209-233834` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
