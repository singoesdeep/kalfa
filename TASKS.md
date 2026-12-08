# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Go port G2 (docs/GOPORT.md): port the process, git, gates, agents (claude and codex providers), prompts and review packages to Go with their tests and parity goldens, in 12 tasks of about 300-400 TypeScript source lines each, so each fits one builder attempt under the $12 task cost ceiling (no more than 45 minutes); ProviderWait (src/runner/provider-wait.ts) and the second-opinion orchestration stay with the runner in G3.

**Run:** `20261208-172111` · branch `kalfa/20261208-172111` · started 2026-12-08T14:21:12.155Z
**Status:** in progress

10/12 done · 1 running · 1 pending · $69.2475+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: internal/jsstr, internal/types and internal/process: JavaScript string helpers, shared runtime shapes, tree kill and shell spawning | done | 2 | `88f9389e` | $4.0845 |
| 2 | `[x]` T2: internal/git: git runner, status, commits, stash, diffs, worktrees, branches, rebase and checked tree paths | done | 1 | `c573ddb3` | $6.0029 |
| 3 | `[x]` T3: internal/gates: running gates with timeouts, aborts, tree kill, bounded drain and output sinks | done | 1 | `51c43b58` | $8.5190 |
| 4 | `[x]` T4: internal/gates: protected paths, glob matching and the reviewer callout | done | 1 | `1e727694` | $6.3964 |
| 5 | `[x]` T5: internal/agents: invoker seam, provider failure classification and reset-time hints | done | 1 | `8a90a9e9` | $8.5857 |
| 6 | `[x]` T6: internal/agents: claude and codex argument building, cmd.exe quoting, budgets, token usage and price estimates | done | 1 | `c63b2729` | $6.2911 |
| 7 | `[x]` T7: internal/agents: claude result and stream parsing, tool events, abort descriptions and codex outcomes | done | 1 | `7e3aeb6d` | $7.5075 |
| 8 | `[x]` T8: internal/agents: runProcess and the claude/codex AgentInvoker with scratch dirs, budget kill and missing-CLI handling | done | 1 | `5fe3e137` | $7.8907 |
| 9 | `[x]` T9: internal/prompts: the autonomy contract, task, retry and review prompts and the review output schema, byte-identical, with parity goldens | done | 1 | `653f8621` | $6.2450 |
| 10 | `[x]` T10: internal/review: review payload parsing, blocking and formatting, claim verification against changed files, churn detection, with parity goldens | done | 1 | `7073d70b` | $7.7246 |
| 11 | `[~]` T11: internal/review: inline diff and reviewTask against a stubbed agents.Invoker and real git | running | 0 | — | $0.0000 |
| 12 | `[ ]` T12: Parity goldens for internal/agents: argument building, cmd quoting, budgets, claude parsing, codex usage and outcomes, failure classification | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261208-172111` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
