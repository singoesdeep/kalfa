# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Finish the autopilot: the `kalfa auto` command and status, the panel, the docs, and landing green work whose review never converges. The engine (src/auto/), provider-failure handling and follow-up splitting are already on this branch. Specified in docs/AUTOPILOT.md.

**Run:** `20261205-232222` · branch `kalfa/20261205-232222` · started 2026-12-05T20:22:22.549Z
**Finished:** 2026-12-05T21:05:20.524Z

4/4 done · ~$3.4901

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` A3: The `kalfa auto` command, status integration and README command row | done | 2 | `df83d670` | $1.0671 |
| 2 | `[x]` A6: With policy.on_review_churn: land, a task whose gates passed every attempt and whose reviews never converged lands instead of blocking | done | 1 | `f056f7b4` | $0.8333 |
| 3 | `[x]` A4: Panel: run the autopilot from the command catalog and show the chain in the Run view | done | 2 | `0206cda4` | $1.1249 |
| 4 | `[x]` A5: Document the autopilot and provider-failure handling | done | 1 | `e16ba01d` | $0.4647 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### A3: The `kalfa auto` command, status integration and README command row

- `tests/auto-cli.test.ts`
- `tests/auto.test.ts`
- `tests/operator-docs.test.ts`
- `tests/panel-commands.test.ts`

`git show df83d670`

### A6: With policy.on_review_churn: land, a task whose gates passed every attempt and whose reviews never converged lands instead of blocking

- `tests/auto.test.ts`
- `tests/runner.test.ts`

`git show f056f7b4`

### A4: Panel: run the autopilot from the command catalog and show the chain in the Run view

- `tests/operator-docs.test.ts`
- `tests/panel-commands.test.ts`
- `tests/panel-data.test.ts`
- `tests/panel-jobs.test.ts`
- `tests/panel-ui-lib.test.ts`
- `tests/panel-ui-live.test.ts`

`git show 0206cda4`


## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
