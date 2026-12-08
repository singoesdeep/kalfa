# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Finish Go port G1 (docs/GOPORT.md): add Go parity tests for config/plan/validate, and port internal/state (dir helpers, redaction, run record types and state.json schema, StateStore with cost totals and ancestor costs, run lock with liveness, chain and queue state, queue lock), internal/journal (journal file, event redaction, one-line descriptions) and the findings ledger and queue file schemas in internal/plan, each with its ported tests and the state/journal parity tests against testdata/parity.

**Run:** `20261208-214933` · branch `kalfa/20261208-214933` · started 2026-12-08T18:49:33.572Z
**Status:** in progress

7/9 done · 1 running · 1 pending · $46.1427

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Go parity tests for config loading, plan loading and kalfa validate text against testdata/parity | done | 1 | `9569cfee` | $1.7976 |
| 2 | `[x]` T2: internal/state: state directory helpers and the Redactor, recovered from stash f53694a | done | 1 | `e7c790a4` | $8.1806 |
| 3 | `[x]` T3: internal/state: run record types and the state.json schema with migrations, recovered from stash f53694a | done | 1 | `47f82cb6` | $9.9840 |
| 4 | `[x]` T4: internal/state: StateStore with atomic writes, cost totals, ancestor chain cost, and the state parity test | done | 1 | `758f7fbc` | $5.8796 |
| 5 | `[x]` T5: internal/state: run lock with exclusive hard-link publish and process liveness on Linux and Windows | done | 1 | `c180351e` | $6.2227 |
| 6 | `[x]` T6: internal/journal: the journal file, BLOCKED.md entries and JSON-preserving event redaction | done | 1 | `c559a8a1` | $8.0693 |
| 7 | `[x]` T7: internal/journal: one-line event descriptions (describe) and the journal parity test | done | 1 | `cf76a7ba` | $6.0089 |
| 8 | `[~]` T8: internal/plan: findings ledger schema (kalfa.findings.json) and queue file schema (kalfa.queue.json) with read/write | running | 0 | — | $0.0000 |
| 9 | `[ ]` T9: internal/state: autopilot chain state, queue state readers/writers and the queue lock | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261208-214933` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
