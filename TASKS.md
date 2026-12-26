# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Add `kalfa audit` (docs/AUDIT.md A1, A2, A4 and the command): detect a project's checks from its files and CI, run each one in a throwaway worktree of HEAD measuring time, memory and flakiness, and produce docs/AUDIT.md, a valid kalfa.audit.yaml whose gates passed, and findings merged into kalfa.findings.json, changing nothing in the checkout without --write.

**Run:** `20261226-020506` · branch `kalfa/20261226-020506` · started 2026-12-25T23:05:07.216Z
**Finished:** 2026-12-26T01:13:00.428Z

8/8 done · $44.5556

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: internal/audit: project detection and candidate commands from project files | done | 1 | `ef5b3338` | $4.7271 |
| 2 | `[x]` T2: internal/audit: candidate commands from CI files, with a strict allowlist | done | 1 | `cf0b37e5` | $6.9421 |
| 3 | `[x]` T3: internal/audit: run the checks in a throwaway worktree, with timeouts, missing tools and flakiness | done | 1 | `48aba85b` | $6.6738 |
| 4 | `[x]` T4: Measure a gate command's peak memory where the OS reports it | done | 1 | `a784ef75` | $3.3340 |
| 5 | `[x]` T5: internal/audit: render kalfa.audit.yaml from the measured checks | done | 1 | `4a192fbb` | $3.9192 |
| 6 | `[x]` T6: internal/audit: the AUDIT.md report and the ledger findings | done | 1 | `297cbde7` | $5.3253 |
| 7 | `[x]` T7: internal/audit: the whole audit, from repository to output files | done | 1 | `2c1d6e06` | $5.8787 |
| 8 | `[x]` T8: The `kalfa audit` command, its help goldens and the guide | done | 1 | `b398ac61` | $7.7555 |

## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
