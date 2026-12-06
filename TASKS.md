# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the open review findings of runs 20261205-001619 (panel round 2), 20261205-222731 and 20261205-232222 (the autopilot), as recorded in kalfa.findings.json.

**Run:** `20261206-001551` · branch `kalfa/20261206-001551` · started 2026-12-05T21:15:51.427Z
**Status:** in progress

18/19 done · 1 running · ~$27.1021+

> Costs are a FLOOR, not a total (`+`): an agent reported neither its
> cost nor token counts Kalfa could price, so its spend is missing here.

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` P1.1: Review findings of run 20261205-001619 in the repository root (1) | done | 1 | `35ad08dc` | $0.5484 |
| 2 | `[x]` P1.2: Review findings of run 20261205-001619 in docs/adr (1) | done | 1 | `a271d0a0` | $0.3986 |
| 3 | `[x]` P1.3: Review findings of run 20261205-001619 in scripts (1) | done | 1 | `334138b3` | $0.3803 |
| 4 | `[x]` P1.4: Review findings of run 20261205-001619 in src/cli (1) | done | 1 | `01b2518b` | $0.4531 |
| 5 | `[x]` P1.5: Review findings of run 20261205-001619 in src/panel (part 1 of 3, 3) | done | 1 | `3eda92e4` | $0.8602 |
| 6 | `[x]` P1.6: Review findings of run 20261205-001619 in src/panel (part 2 of 3, 6) | done | 1 | `66cfdd9c` | $1.0065 |
| 7 | `[x]` P1.7: Review findings of run 20261205-001619 in src/panel (part 3 of 3, 2) | done | 1 | `f5649a91` | $1.0032 |
| 8 | `[x]` P1.8: Review findings of run 20261205-001619 in src/state (1) | done | 1 | `28a3b55d` | $0.6487 |
| 9 | `[x]` P1.9: Review findings of run 20261205-001619 in tests (5) | done | 1 | `dee61b2b` | $0.6662 |
| 10 | `[x]` E1.1: Review findings of run 20261205-222731 in src/agents (3) | done | 1 | `299bebbd` | $0.6210 |
| 11 | `[x]` E1.2: Review findings of run 20261205-222731 in src/auto (4) | done | 3 | `18e03855` | $2.9456 |
| 12 | `[x]` E1.3: Review findings of run 20261205-222731 in src/followup (2) | done | 1 | `953d9472` | $0.4354 |
| 13 | `[x]` E1.4: Review findings of run 20261205-222731 in src/runner (2) | done | 1 | `f6c0aa8d` | $1.6058 |
| 14 | `[x]` C2.1: Review findings of run 20261205-232222 in the repository root (3) | done | 1 | `2329528d` | $4.2207 |
| 15 | `[x]` C2.2: Review findings of run 20261205-232222 in src/cli (2) | done | 1 | `f914ecb3` | $2.7725 |
| 16 | `[x]` C2.3: Review findings of run 20261205-232222 in src/followup (2) | done | 1 | `303cec6b` | $4.3629 |
| 17 | `[x]` C2.4: Review findings of run 20261205-232222 in src/journal (1) | done | 1 | `8b994dc4` | $1.0982 |
| 18 | `[x]` C2.5: Review findings of run 20261205-232222 in src/panel (2) | done | 1 | `89ecc851` | $3.0746 |
| 19 | `[~]` C2.6: Review findings of run 20261205-232222 in src/runner (3) | running | 0 | — | $0.0000 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### P1.1: Review findings of run 20261205-001619 in the repository root (1)

- `tests/panel-data.test.ts`

`git show 35ad08dc`

### P1.2: Review findings of run 20261205-001619 in docs/adr (1)

- `tests/panel-security.test.ts`

`git show a271d0a0`

### P1.3: Review findings of run 20261205-001619 in scripts (1)

- `tests/panel-server.test.ts`

`git show 334138b3`

### P1.4: Review findings of run 20261205-001619 in src/cli (1)

- `tests/panel-read-findings.test.ts`

`git show 01b2518b`

### P1.5: Review findings of run 20261205-001619 in src/panel (part 1 of 3, 3)

- `tests/panel-jobs.test.ts`
- `tests/panel-read-findings.test.ts`

`git show 3eda92e4`

### P1.6: Review findings of run 20261205-001619 in src/panel (part 2 of 3, 6)

- `tests/panel-ui-history.test.ts`
- `tests/panel-ui-live.test.ts`

`git show 66cfdd9c`

### P1.7: Review findings of run 20261205-001619 in src/panel (part 3 of 3, 2)

- `tests/panel-dom-stub.ts`
- `tests/panel-ui-live.test.ts`

`git show f5649a91`

### P1.8: Review findings of run 20261205-001619 in src/state (1)

- `tests/panel-read-findings.test.ts`

`git show 28a3b55d`

### P1.9: Review findings of run 20261205-001619 in tests (5)

- `tests/operator-docs.test.ts`
- `tests/panel-docs-adr-read.test.ts`
- `tests/panel-ui-live.test.ts`
- `tests/panel-ui-static.test.ts`

`git show dee61b2b`

### E1.1: Review findings of run 20261205-222731 in src/agents (3)

- `tests/provider-unavailable.test.ts`

`git show 299bebbd`

### E1.2: Review findings of run 20261205-222731 in src/auto (4)

- `tests/auto.test.ts`

`git show 18e03855`

### E1.3: Review findings of run 20261205-222731 in src/followup (2)

- `tests/followup.test.ts`

`git show 953d9472`

### E1.4: Review findings of run 20261205-222731 in src/runner (2)

- `tests/parallel.test.ts`
- `tests/provider-unavailable.test.ts`

`git show f6c0aa8d`

### C2.1: Review findings of run 20261205-232222 in the repository root (3)

- `tests/auto-cli.test.ts`
- `tests/operator-docs.test.ts`

`git show 2329528d`

### C2.2: Review findings of run 20261205-232222 in src/cli (2)

- `tests/auto-cli.test.ts`

`git show f914ecb3`

### C2.3: Review findings of run 20261205-232222 in src/followup (2)

- `tests/followup.test.ts`

`git show 303cec6b`

### C2.4: Review findings of run 20261205-232222 in src/journal (1)

- `tests/auto-cli.test.ts`

`git show 8b994dc4`

### C2.5: Review findings of run 20261205-232222 in src/panel (2)

- `tests/panel-data.test.ts`
- `tests/panel-ui-live.test.ts`

`git show 89ecc851`

### C2.6: Review findings of run 20261205-232222 in src/runner (3)

- `tests/auto-cli.test.ts`
- `tests/runner.test.ts`

(not committed — the work is in the stash)


## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
