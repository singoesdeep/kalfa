# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Close the Go port: fix or answer every open review finding of the port runs (G1-G5), and make the Go test suite fast enough to be a cheap gate.

**Run:** `20261211-002454` · branch `kalfa/20261211-002454` · started 2026-12-10T21:24:55.737Z
**Status:** in progress

5/7 done · 1 running · 1 pending · $31.1918

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Doctor and notify parity: Windows path resolution, probe timeout tests, notify error prefix | done | 1 | `9a31f8f9` | $6.2343 |
| 2 | `[x]` T2: Text and encoding parity: JSON escaping, U+2028/2029, invalid UTF-8 decoding | done | 1 | `e83b76f3` | $9.6152 |
| 3 | `[x]` T3: Agents, gates and process: Windows kill exit code, reset-time quirk, missing-CLI detection, test names | done | 1 | `0da104da` | $4.7480 |
| 4 | `[x]` T4: State, journal, plan and parity tooling findings | done | 1 | `159f6de6` | $7.6641 |
| 5 | `[x]` T5: Planning and runner findings | done | 1 | `f9406c38` | $2.9302 |
| 6 | `[~]` T6: Panel and CLI findings: Origin header, OPTIONS *, directory listings, job cancel, SIGTERM, status test names | running | 0 | — | $0.0000 |
| 7 | `[ ]` T7: Make go test ./... fast | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261211-002454` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
