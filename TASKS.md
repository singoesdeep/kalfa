# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Go port G2 (docs/GOPORT.md): port the process, git, gates, agents (claude and codex providers), prompts and review packages to Go with their tests and parity goldens, in 12 tasks of about 300-400 TypeScript source lines each, so each fits one builder attempt under the $12 task cost ceiling (no more than 45 minutes); ProviderWait (src/runner/provider-wait.ts) and the second-opinion orchestration stay with the runner in G3.

**Run:** `20261208-172111` · branch `kalfa/20261208-172111` · started 2026-12-08T14:21:12.155Z
**Finished:** 2026-12-08T14:32:40.300Z

0/12 done · 1 blocked · 11 pending · $0.0000+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[!]` T1: internal/jsstr, internal/types and internal/process: JavaScript string helpers, shared runtime shapes, tree kill and shell spawning | blocked | 1 | — | $0.0000 |
| 2 | `[ ]` T2: internal/git: git runner, status, commits, stash, diffs, worktrees, branches, rebase and checked tree paths | pending | 0 | — | — |
| 3 | `[ ]` T3: internal/gates: running gates with timeouts, aborts, tree kill, bounded drain and output sinks | pending | 0 | — | — |
| 4 | `[ ]` T4: internal/gates: protected paths, glob matching and the reviewer callout | pending | 0 | — | — |
| 5 | `[ ]` T5: internal/agents: invoker seam, provider failure classification and reset-time hints | pending | 0 | — | — |
| 6 | `[ ]` T6: internal/agents: claude and codex argument building, cmd.exe quoting, budgets, token usage and price estimates | pending | 0 | — | — |
| 7 | `[ ]` T7: internal/agents: claude result and stream parsing, tool events, abort descriptions and codex outcomes | pending | 0 | — | — |
| 8 | `[ ]` T8: internal/agents: runProcess and the claude/codex AgentInvoker with scratch dirs, budget kill and missing-CLI handling | pending | 0 | — | — |
| 9 | `[ ]` T9: internal/prompts: the autonomy contract, task, retry and review prompts and the review output schema, byte-identical, with parity goldens | pending | 0 | — | — |
| 10 | `[ ]` T10: internal/review: review payload parsing, blocking and formatting, claim verification against changed files, churn detection, with parity goldens | pending | 0 | — | — |
| 11 | `[ ]` T11: internal/review: inline diff and reviewTask against a stubbed agents.Invoker and real git | pending | 0 | — | — |
| 12 | `[ ]` T12: Parity goldens for internal/agents: argument building, cmd quoting, budgets, claude parsing, codex usage and outcomes, failure classification | pending | 0 | — | — |

## Needs you

### T1: internal/jsstr, internal/types and internal/process: JavaScript string helpers, shared runtime shapes, tree kill and shell spawning

- **Status:** blocked
- **Reason:** no attempt passed verification in 3 attempts
- **Last attempt:** the worker did not complete
- **Decisions recorded:** 3 — its own account of why, inside the stash below
- **Abandoned work:** parked in stash `7f24b778` — `git stash list` to find it, `git stash apply` to bring it back


## Next

- `kalfa run --run-id 20261208-172111` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
