# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Go port G5 (docs/GOPORT.md): the cmd/kalfa CLI with every command, flag, help text and exit code (internal/cli), the panel HTTP API in internal/panel serving the embedded src/panel/ui, and the end-to-end parity suite against the TypeScript CLI. The plan has 19 tasks, more than the usual 12, because each task has to fit one 45-minute builder attempt. G5 still has to port src/config/init.ts, src/runner/stop.ts and src/cli/{status,watch,render,run-note,run-prose,auto,queue,gc}.ts, which earlier goals never ported, plus about 3,000 lines of panel server code and roughly 300 test cases. Splitting G5 into two queue goals would let the queue mark the CLI done while the panel and the parity suite were still missing.

**Run:** `20261209-233834` · branch `kalfa/20261209-233834` · started 2026-12-09T20:38:35.486Z
**Status:** in progress

17/19 done · 1 running · 1 pending · $148.0002+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: internal/cli skeleton on cobra: the full command tree, commander-identical help, parse errors, --version, with parity goldens | done | 2 | `ef9c2b9b` | $8.7979 |
| 2 | `[x]` T2: CLI: contract, validate, doctor, followup, gc and queue add/list/remove/skip | done | 1 | `ff427a20` | $7.7058 |
| 3 | `[x]` T3: kalfa init: starter files, templates and the init command | done | 1 | `782735fa` | $5.8019 |
| 4 | `[x]` T4: kalfa stop: port src/runner/stop.ts and the stop command | done | 1 | `7e0defdc` | $5.7723 |
| 5 | `[x]` T5: kalfa status (without --watch): port src/cli/status.ts | done | 1 | `ea3d3dca` | $7.0084 |
| 6 | `[x]` T6: kalfa status --watch: port src/cli/watch.ts | done | 1 | `c89fe600` | $9.6796 |
| 7 | `[x]` T7: Run output: the event renderer, run prose and the fresh-run note | done | 1 | `2e63f761` | $7.7938 |
| 8 | `[x]` T8: kalfa run: preflight, lock, worktree, runner, notifications and exit codes | done | 1 | `662842a9` | $8.5729 |
| 9 | `[x]` T9: kalfa spec and kalfa plan: the planner commands and the interview | done | 1 | `7f8acc26` | $4.7074 |
| 10 | `[x]` T10: kalfa auto (including --queue): port src/cli/auto.ts | done | 3 | `73bf00a5` | $11.9329 |
| 11 | `[x]` T11: internal/panel foundation: route matching, HttpError, security rules and SSE | done | 1 | `92f6639b` | $5.9239 |
| 12 | `[x]` T12: internal/panel server: admission rules, API dispatch, embedded static UI and ping | done | 1 | `47753f0b` | $14.2890 |
| 13 | `[x]` T13: Panel read API, part 1: runs, artifacts and the journal (including the SSE stream) | done | 1 | `753153f6` | $11.7157 |
| 14 | `[x]` T14: Panel read API, part 2: overview, autopilot, queue, plan, config, doctor, contract, findings and docs | done | 1 | `28dd8136` | $15.7945 |
| 15 | `[x]` T15: Panel command catalog: CATALOG, EXCLUDED, buildArgv and isDangerous | done | 1 | `88a4a54b` | $6.7987 |
| 16 | `[x]` T16: Panel jobs: JobManager and the /api/commands and /api/jobs routes | done | 1 | `636603a3` | $12.9396 |
| 17 | `[x]` T17: kalfa panel command: wiring the Go panel into the CLI | done | 1 | `c390329b` | $2.7658 |
| 18 | `[~]` T18: End-to-end parity harness: fake providers, the TypeScript golden generator and the Go comparison, with the first scenarios | running | 0 | — | $0.0000 |
| 19 | `[ ]` T19: End-to-end parity scenarios: blocked and resume, followup, queue, stop, watch, auto, plan and panel | pending | 0 | — | $0.0000 |

## Next

- `kalfa run --run-id 20261209-233834` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
