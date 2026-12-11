# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Cutover to Go: the Go binary is the only kalfa. Move the embedded panel UI into the Go tree, remove the TypeScript sources, tests, build output and npm package files, make every check run without npm, ship release binaries from GitHub Actions, and document go install and the release downloads as the way to install.

**Run:** `20261211-220156` · branch `kalfa/20261211-220156` · started 2026-12-11T19:01:57.570Z
**Status:** in progress

1/4 done · 1 running · 2 pending · $6.2257

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Move the panel UI and its embed package out of src/ into internal/panelui | done | 2 | `0d790d97` | $6.2257 |
| 2 | `[~]` T2: Remove the TypeScript implementation, its tests, build output and npm package files | running | 0 | — | $0.0000 |
| 3 | `[ ]` T3: CI without npm, release binaries from GitHub Actions, version from the build | pending | 0 | — | — |
| 4 | `[ ]` T4: Install and development docs for the Go binary | pending | 0 | — | — |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### T1: Move the panel UI and its embed package out of src/ into internal/panelui

- `tests/panel-server.test.ts`
- `tests/panel-ui-handshake.test.ts`
- `tests/panel-ui-history.test.ts`
- `tests/panel-ui-lib.test.ts`
- `tests/panel-ui-live.test.ts`
- `tests/panel-ui-readers.test.ts`
- `tests/panel-ui-shell.test.ts`
- `tests/panel-ui-static.test.ts`
- `tests/panel-ui-views.test.ts`

`git show 0d790d97`

### T2: Remove the TypeScript implementation, its tests, build output and npm package files

- `tests/adr-renumber.test.ts`
- `tests/adr.test.ts`
- `tests/artifacts.test.ts`
- `tests/auto-cli.test.ts`
- `tests/auto.test.ts`
- `tests/board.test.ts`
- `tests/ceiling.test.ts`
- `tests/chain-cost.test.ts`
- `tests/claims.test.ts`
- `tests/claude-args.test.ts`
- `tests/codex-cost.test.ts`
- `tests/contract.test.ts`
- `tests/convergence.test.ts`
- `tests/deps.test.ts`
- `tests/doctor-render.test.ts`
- `tests/doctor.test.ts`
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
- `tests/followup.test.ts`
- `tests/gates.test.ts`
- `tests/gc.test.ts`
- `tests/generate.test.ts`
- `tests/git-status.test.ts`
- `tests/init.test.ts`
- `tests/journal-redact.test.ts`
- `tests/lock-exclusive.test.ts`
- `tests/lock-partial-write.test.ts`
- `tests/lock.test.ts`
- `tests/notify.test.ts`
- `tests/observability.test.ts`
- `tests/operator-docs.test.ts`
- `tests/panel-commands.test.ts`
- `tests/panel-data.test.ts`
- `tests/panel-docs-adr-read.test.ts`
- `tests/panel-dom-stub.ts`
- `tests/panel-http.ts`
- `tests/panel-jobs.test.ts`
- `tests/panel-journal-stream.test.ts`
- `tests/panel-read-findings.test.ts`
- `tests/panel-repo.ts`
- `tests/panel-security.test.ts`
- `tests/panel-server.test.ts`
- `tests/panel-ui-handshake.test.ts`
- `tests/panel-ui-history.test.ts`
- `tests/panel-ui-lib.test.ts`
- `tests/panel-ui-live.test.ts`
- `tests/panel-ui-readers.test.ts`
- `tests/panel-ui-shell.test.ts`
- `tests/panel-ui-static.test.ts`
- `tests/panel-ui-views.test.ts`
- `tests/parallel.test.ts`
- `tests/plan.test.ts`
- `tests/planner-config.test.ts`
- `tests/protected.test.ts`
- `tests/provider-scratch.test.ts`
- `tests/provider-unavailable.test.ts`
- `tests/provider.test.ts`
- `tests/queue-engine.test.ts`
- `tests/queue-file.test.ts`
- `tests/queue-lock-race.test.ts`
- `tests/queue-plan-goal.test.ts`
- `tests/queue-report.test.ts`
- `tests/replan.test.ts`
- `tests/review.test.ts`
- `tests/reviewer-setup.test.ts`
- `tests/run-note.test.ts`
- `tests/runner.test.ts`
- `tests/source-text.test.ts`
- `tests/state-schema.test.ts`
- `tests/statedir.test.ts`
- `tests/status-liveness.test.ts`
- `tests/stop.test.ts`
- `tests/watch.test.ts`
- `tests/worktree.test.ts`

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261211-220156` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
