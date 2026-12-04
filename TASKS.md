# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Add `kalfa panel`: a local web interface that runs every kalfa command, shows its output live, follows a running build, and browses everything a run recorded. Specified in docs/PANEL.md.

**Run:** `20261204-171053` · branch `kalfa/20261204-171053` · started 2026-12-04T14:10:53.697Z
**Finished:** 2026-12-04T16:15:13.761Z

6/6 done · ~$45.1993

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` P1: Panel server, security, asset pipeline and the `kalfa panel` command | done | 1 | `9cdc2343` | $5.6853 |
| 2 | `[x]` P2: Panel read API: overview, plan, config, doctor, runs, artifacts, journal stream, findings, documents | done | 2 | `b16b27f8` | $8.3597 |
| 3 | `[x]` P3: Panel command catalog and job runner with live output streams | done | 1 | `a3f7a722` | $5.9862 |
| 4 | `[x]` P4: Panel interface: design system, shell, the Run view and the Commands view | done | 1 | `a29ed9b0` | $10.9809 |
| 5 | `[x]` P5: Panel interface: History and artifact viewers, Plan, Findings, Documents, Doctor, Config | done | 2 | `af212f97` | $11.3316 |
| 6 | `[x]` P6: Document the panel: README, command table, known limitations, agent skill template | done | 1 | `25d12eef` | $2.8556 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### P1: Panel server, security, asset pipeline and the `kalfa panel` command

- `tests/operator-docs.test.ts`
- `tests/panel-http.ts`
- `tests/panel-security.test.ts`
- `tests/panel-server.test.ts`

`git show 9cdc2343`

### P2: Panel read API: overview, plan, config, doctor, runs, artifacts, journal stream, findings, documents

- `tests/panel-data.test.ts`
- `tests/panel-journal-stream.test.ts`
- `tests/panel-repo.ts`

`git show b16b27f8`

### P3: Panel command catalog and job runner with live output streams

- `tests/panel-commands.test.ts`
- `tests/panel-jobs.test.ts`

`git show a3f7a722`

### P4: Panel interface: design system, shell, the Run view and the Commands view

- `tests/panel-server.test.ts`
- `tests/panel-ui-lib.test.ts`
- `tests/panel-ui-static.test.ts`

`git show a29ed9b0`

### P5: Panel interface: History and artifact viewers, Plan, Findings, Documents, Doctor, Config

- `tests/fixtures/panel/attempt/builder.report.md`
- `tests/fixtures/panel/attempt/builder.stdout.log`
- `tests/fixtures/panel/attempt/builder.tools.jsonl`
- `tests/fixtures/panel/attempt/decision.json`
- `tests/fixtures/panel/attempt/diff.patch`
- `tests/fixtures/panel/attempt/gates/typecheck.stderr.log`
- `tests/fixtures/panel/attempt/gates/typecheck.stdout.log`
- `tests/fixtures/panel/attempt/gates/unit_tests.stderr.log`
- `tests/fixtures/panel/attempt/gates/unit_tests.stdout.log`
- `tests/fixtures/panel/attempt/landing-gates/build.stdout.log`
- `tests/fixtures/panel/attempt/review.findings.json`
- `tests/fixtures/panel/kalfa.findings.json`
- `tests/panel-dom-stub.ts`
- `tests/panel-ui-readers.test.ts`
- `tests/panel-ui-static.test.ts`
- `tests/panel-ui-views.test.ts`

`git show af212f97`

### P6: Document the panel: README, command table, known limitations, agent skill template

- `tests/operator-docs.test.ts`

`git show 25d12eef`


## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
