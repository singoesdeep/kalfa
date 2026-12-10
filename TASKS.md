# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Close the Go port: fix or answer every open review finding of the port runs (G1-G5), and make the Go test suite fast enough to be a cheap gate.

**Run:** `20261211-002454` · branch `kalfa/20261211-002454` · started 2026-12-10T21:24:55.737Z
**Status:** in progress

0/7 done · 1 running · 6 pending · $0.0000

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[~]` T1: Doctor and notify parity: Windows path resolution, probe timeout tests, notify error prefix | running | 0 | — | $0.0000 |
| 2 | `[ ]` T2: Text and encoding parity: JSON escaping, U+2028/2029, invalid UTF-8 decoding | pending | 0 | — | — |
| 3 | `[ ]` T3: Agents, gates and process: Windows kill exit code, reset-time quirk, missing-CLI detection, test names | pending | 0 | — | — |
| 4 | `[ ]` T4: State, journal, plan and parity tooling findings | pending | 0 | — | — |
| 5 | `[ ]` T5: Planning and runner findings | pending | 0 | — | — |
| 6 | `[ ]` T6: Panel and CLI findings: Origin header, OPTIONS *, directory listings, job cancel, SIGTERM, status test names | pending | 0 | — | — |
| 7 | `[ ]` T7: Make go test ./... fast | pending | 0 | — | — |

## Next

- `kalfa run --run-id 20261211-002454` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
