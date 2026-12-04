# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the 39 open review finding(s) of run 20261204-171053 (round 1).

**Run:** `20261205-001619` · branch `kalfa/20261205-001619` · started 2026-12-04T21:16:20.224Z
**Finished:** 2026-12-04T22:48:20.081Z

8/8 done · ~$33.4417

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` F1.1: Review findings in the repository root (4) | done | 1 | `dd3e6019` | $2.1985 |
| 2 | `[x]` F1.2: Review findings in scripts (1) | done | 1 | `679c95b9` | $0.5994 |
| 3 | `[x]` F1.3: Review findings in the panel server and its security checks (4) | done | 1 | `fa7f790f` | $4.1376 |
| 4 | `[x]` F1.5: Review findings in the panel read API (8) | done | 1 | `83193d4d` | $7.1970 |
| 5 | `[x]` F1.6: Review findings in the panel job runner (3) | done | 1 | `bff62668` | $2.7502 |
| 6 | `[x]` F1.7: Review findings in the panel Run and Commands views (8) | done | 2 | `91ded56e` | $5.3691 |
| 7 | `[x]` F1.8: Review findings in the panel History view, viewers and Markdown (7) | done | 1 | `3a962b93` | $7.6774 |
| 8 | `[x]` F1.4: Review findings in tests (4) | done | 1 | `b560bb28` | $3.5125 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### F1.1: Review findings in the repository root (4)

- `tests/operator-docs.test.ts`

`git show dd3e6019`

### F1.2: Review findings in scripts (1)

- `tests/panel-server.test.ts`

`git show 679c95b9`

### F1.3: Review findings in the panel server and its security checks (4)

- `tests/operator-docs.test.ts`
- `tests/panel-http.ts`
- `tests/panel-security.test.ts`
- `tests/panel-server.test.ts`

`git show fa7f790f`

### F1.5: Review findings in the panel read API (8)

- `tests/panel-docs-adr-read.test.ts`
- `tests/panel-read-findings.test.ts`

`git show 83193d4d`

### F1.6: Review findings in the panel job runner (3)

- `tests/panel-jobs.test.ts`

`git show bff62668`

### F1.7: Review findings in the panel Run and Commands views (8)

- `tests/panel-ui-live.test.ts`
- `tests/panel-ui-shell.test.ts`

`git show 91ded56e`

### F1.8: Review findings in the panel History view, viewers and Markdown (7)

- `tests/panel-ui-history.test.ts`

`git show 3a962b93`

### F1.4: Review findings in tests (4)

- `tests/operator-docs.test.ts`
- `tests/panel-security.test.ts`
- `tests/panel-ui-handshake.test.ts`
- `tests/panel-ui-static.test.ts`

`git show b560bb28`


## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
