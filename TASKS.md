# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Fix the seven Kalfa weaknesses specified in docs/SPEC.md (W1–W7: real regression tests in the contract, status liveness and kalfa stop, ADR reference rewriting on renumber, kalfa followup with a committed findings ledger, follow-up convergence caps, chain cost budget, accurate --new note) plus docs, keeping old run state loadable and resumable.

**Run:** `20261201-223849` · branch `kalfa/20261201-223849` · started 2026-12-01T19:38:49.344Z
**Status:** in progress

2/7 done · 1 blocked · 4 pending · ~$15.3725

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` K1: Contract: require regression tests on the real code path | done | 1 | `39ef40d2` | $0.5851 |
| 2 | `[x]` K2: ADR renumbering rewrites references and records the map | done | 3 | `4d72f12d` | $5.6507 |
| 3 | `[!]` K3: status liveness, kalfa stop, and an accurate --new note | blocked | 2 | — | $9.1366 |
| 4 | `[ ]` K4: kalfa followup and the committed findings ledger | pending | 0 | — | — |
| 5 | `[ ]` K5: Follow-up convergence: round cap, reopened findings, trend | pending | 0 | — | — |
| 6 | `[ ]` K6: Chain cost budget across follow-up runs | pending | 0 | — | — |
| 7 | `[ ]` K7: Docs: README and operator skill text | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### K1: Contract: require regression tests on the real code path

- `tests/contract.test.ts`

`git show 39ef40d2`

### K2: ADR renumbering rewrites references and records the map

- `tests/adr-renumber.test.ts`
- `tests/parallel.test.ts`

`git show 4d72f12d`

### K3: status liveness, kalfa stop, and an accurate --new note

- `tests/run-note.test.ts`
- `tests/status-liveness.test.ts`
- `tests/stop.test.ts`

(not landed — the work is on `kalfa/20261201-223849--K3-blocked`)


## Needs you

### K3: status liveness, kalfa stop, and an accurate --new note

- **Status:** blocked
- **Reason:** task cost ceiling $9.00 reached — stopped after 2 attempt(s), before the task passed
- **Last attempt:** the worker did not complete
- **Decisions recorded:** 4 — its own account of why, on the branch below
- **Abandoned work:** committed to branch `kalfa/20261201-223849--K3-blocked` — `git log -p kalfa/20261201-223849..kalfa/20261201-223849--K3-blocked` to read it, `git cherry-pick kalfa/20261201-223849..kalfa/20261201-223849--K3-blocked` to bring it over


## Next

- `kalfa run --run-id 20261201-223849` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
