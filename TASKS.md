# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Finish the Kalfa weaknesses left after run 20261201-223849: kalfa followup with a committed findings ledger (W4, with the simplified overwrite rule), follow-up convergence (W5), chain cost budget (W6), and docs. W1, W2, W3 and W7 already landed; do not rework them.

**Run:** `20261202-072218` · branch `kalfa/20261202-072218` · started 2026-12-02T04:22:18.521Z
**Status:** in progress

1/4 done · 3 pending · ~$2.5228

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` K4: kalfa followup and the committed findings ledger | done | 2 | `abe0161f` | $2.5228 |
| 2 | `[ ]` K5: Follow-up convergence: round cap, reopened findings, trend | pending | 0 | — | — |
| 3 | `[ ]` K6: Chain cost budget across follow-up runs | pending | 0 | — | — |
| 4 | `[ ]` K7: Docs: README and operator skill text | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### K4: kalfa followup and the committed findings ledger

- `tests/artifacts.test.ts`
- `tests/followup.test.ts`

`git show abe0161f`


## Next

- `kalfa run --run-id 20261202-072218` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
