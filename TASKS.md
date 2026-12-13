# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Reliability round (docs/HANDOFF.md H3, H3b, H3c): agent and gate processes die with their attempt, parallel lanes coordinate gates and respect the machine's memory and CPU, a provider outage or crash is resumable and recognised, goals with blocked tasks do not count as done, reviews keep their budget, and kalfa can register itself to resume after a reboot.

**Run:** `20261212-181919` · branch `kalfa/20261212-181919` · started 2026-12-12T15:19:21.209Z
**Status:** in progress

7/9 done · 1 running · 1 pending · $69.6514

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Run every agent and gate in a Windows job object or a POSIX process group and kill the whole group when the attempt ends | done | 1 | `7720dbe8` | $7.7121 |
| 2 | `[x]` T2: A repository-wide gate slot and a CPU share for gates and agents in parallel mode | done | 1 | `b6cb5c82` | $10.0347 |
| 3 | `[x]` T3: Memory- and CPU-aware lane admission, saturation reporting and a memory sample in the run's artifacts | done | 1 | `bd1d4642` | $10.0220 |
| 4 | `[x]` T4: Parallel-mode builder prompt runs only targeted tests, and the default builder gets strict_mcp_config | done | 1 | `732582a5` | $3.0892 |
| 5 | `[x]` T5: A provider outage is resumable: chains keep lastStop, queues keep the goal running, and the cause line prefers codex's own error | done | 1 | `ea47dc29` | $12.6299 |
| 6 | `[x]` T6: Crash detection in status, kalfa auto --resume --if-needed, and kalfa auto --new | done | 1 | `8bc1e69e` | $20.4883 |
| 7 | `[x]` T7: kalfa service install|uninstall|status registers a per-user job that runs kalfa auto --resume --if-needed at logon | done | 1 | `55bd4d5b` | $5.6751 |
| 8 | `[~]` T8: A goal with blocked tasks is not converged, and the review keeps a reserved share of the task budget | running | 0 | — | $0.0000 |
| 9 | `[ ]` T9: The e2e package declares its inputs to the go test cache, and HANDOFF.md records what this goal closed | pending | 0 | — | $0.0000 |

## Next

- `kalfa run --run-id 20261212-181919` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
