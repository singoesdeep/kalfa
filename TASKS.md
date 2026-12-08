# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Go port G1 (docs/GOPORT.md): port the config, state, journal and plan packages to Go with their tests, and add scripts/parity.mjs and the first parity tests (config loading, validation messages, state round-trips, event descriptions). Each task fits one 45-minute builder attempt.

**Run:** `20261208-151318` · branch `kalfa/20261208-151318` · started 2026-12-08T12:13:18.795Z
**Finished:** 2026-12-08T14:07:08.619Z

5/12 done · 1 blocked · 6 skipped · $45.1942

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: internal/validation issue helpers and internal/plan schema, topo order and dependency analysis | done | 1 | `94eb8039` | $6.1637 |
| 2 | `[x]` T2: internal/config: kalfa.yaml schema, defaults and validation | done | 1 | `b4131671` | $11.5722 |
| 3 | `[x]` T3: internal/config: loading kalfa.yaml and plan files with exact error messages | done | 1 | `d5e114c4` | $4.2447 |
| 4 | `[!]` T4: internal/state: state dir helpers, redaction, run record types and state.json schema | blocked | 1 | — | $12.2083 |
| 5 | `[-]` T5: internal/state: StateStore with atomic writes, cost totals and chain cost | skipped | 0 | — | $0.0000 |
| 6 | `[-]` T6: internal/state: run lock with exclusive acquire and liveness checks | skipped | 0 | — | $0.0000 |
| 7 | `[-]` T7: internal/journal: events, journal file, redaction and one-line event descriptions | skipped | 0 | — | $0.0000 |
| 8 | `[-]` T8: internal/plan: findings ledger and queue file schemas, read/write and queue lock | skipped | 0 | — | $0.0000 |
| 9 | `[-]` T9: internal/state: chain state and queue state readers/writers | skipped | 0 | — | $0.0000 |
| 10 | `[x]` T10: `kalfa validate` report text and wave formatting in Go | done | 1 | `7d2969b5` | $4.0400 |
| 11 | `[x]` T11: scripts/parity.mjs: generate TypeScript golden outputs into testdata/parity | done | 1 | `efa1c2bb` | $6.9654 |
| 12 | `[-]` T12: Go parity tests against testdata/parity goldens | skipped | 0 | — | $0.0000 |

## Needs you

### T4: internal/state: state dir helpers, redaction, run record types and state.json schema

- **Status:** blocked
- **Reason:** reviewer could not run: the agent reached the cost budget it was given (--max-budget-usd) and was stopped — its work is incomplete. The run or task cost ceiling is what set that budget.
- **Last attempt:** the reviewer could not be read
- **Decisions recorded:** 3 — its own account of why, inside the stash below
- **Abandoned work:** parked in stash `f53694a7` — `git stash list` to find it, `git stash apply` to bring it back

### T5: internal/state: StateStore with atomic writes, cost totals and chain cost

- **Status:** skipped
- **Reason:** dependencies not satisfied: T4

### T6: internal/state: run lock with exclusive acquire and liveness checks

- **Status:** skipped
- **Reason:** dependencies not satisfied: T4

### T7: internal/journal: events, journal file, redaction and one-line event descriptions

- **Status:** skipped
- **Reason:** dependencies not satisfied: T4

### T8: internal/plan: findings ledger and queue file schemas, read/write and queue lock

- **Status:** skipped
- **Reason:** dependencies not satisfied: T6

### T9: internal/state: chain state and queue state readers/writers

- **Status:** skipped
- **Reason:** dependencies not satisfied: T5, T8

### T12: Go parity tests against testdata/parity goldens

- **Status:** skipped
- **Reason:** dependencies not satisfied: T5, T7, T9


## Next

- `kalfa run --run-id 20261208-151318` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
