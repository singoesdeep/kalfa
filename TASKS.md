# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Web research part A (docs/RESEARCH.md R1 to R4, as the research kind of docs/BEYOND-TESTS.md): web access off by default behind policy.web, host rules for the researcher, Kalfa-made snapshots of every cited source, and a deterministic citations gate. R5 (reviewing research) and R6 (research before planning) are left for part B.

**Run:** `20261226-072449` · branch `kalfa/20261226-072449` · started 2026-12-26T04:24:50.388Z
**Status:** in progress

2/7 done · 1 running · 4 pending · $8.4861

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: policy.web, web_allow, web_deny and web_snapshot_max_mb, and research refused while web is off | done | 1 | `5f053b77` | $4.6285 |
| 2 | `[x]` T2: The claude researcher gets policy.web_allow and web_deny as WebFetch domain rules | done | 1 | `07d49b55` | $3.0933 |
| 3 | `[~]` T3: internal/research: parse a research document and check its citations | running | 0 | — | $0.7644 |
| 4 | `[ ]` T4: internal/research: fetch and snapshot the cited sources with limits and host rules | pending | 0 | — | $0.0000 |
| 5 | `[ ]` T5: Research prompts: the document's rules, a retry without a shell, and snapshots as required reading | pending | 0 | — | $0.0000 |
| 6 | `[ ]` T6: The runner snapshots the cited sources and runs the citations gate on every research task | pending | 0 | — | $0.0000 |
| 7 | `[ ]` T7: A codex researcher: web search detected and turned on, and its document written by Kalfa | pending | 0 | — | $0.0000 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### T3: internal/research: parse a research document and check its citations

- `internal/research/check.go`

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261226-072449` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
