# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Cutover to Go: the Go binary is the only kalfa. Move the embedded panel UI into the Go tree, remove the TypeScript sources, tests, build output and npm package files, make every check run without npm, ship release binaries from GitHub Actions, and document go install and the release downloads as the way to install.

**Run:** `20261211-220156` · branch `kalfa/20261211-220156` · started 2026-12-11T19:01:57.570Z
**Status:** in progress

0/4 done · 1 running · 3 pending · $0.8924

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[~]` T1: Move the panel UI and its embed package out of src/ into internal/panelui | running | 1 | — | $0.8924 |
| 2 | `[ ]` T2: Remove the TypeScript implementation, its tests, build output and npm package files | pending | 0 | — | — |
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

(not committed — the work is in the stash)


## Next

- `kalfa run --run-id 20261211-220156` — retry what is unfinished; done tasks are skipped
- Fix the plan first if a task blocked because it was wrong, not because it was hard
