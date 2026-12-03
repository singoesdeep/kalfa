# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Follow up the 15 open review finding(s) of run 20261203-124337 (round 1).

**Run:** `20261203-134720` · branch `kalfa/20261203-134720` · started 2026-12-03T10:47:20.515Z
**Finished:** 2026-12-03T12:12:54.595Z

9/9 done · ~$18.2882

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` F1.1: Review findings in the repository root (2) | done | 1 | `01b80275` | $1.9260 |
| 2 | `[x]` F1.2: Review findings in src/agents (2) | done | 1 | `274fdb13` | $0.9060 |
| 3 | `[x]` F1.5: Review findings in src/git (1) | done | 1 | `388aff9a` | $3.0444 |
| 4 | `[x]` F1.7: Review findings in src/runner (1) | done | 1 | `04fe83da` | $0.9680 |
| 5 | `[x]` F1.3: Review findings in src/doctor (1) | done | 1 | `7431f25d` | $0.7684 |
| 6 | `[x]` F1.6: Review findings in src/process (1) | done | 1 | `32e87ba1` | $0.7166 |
| 7 | `[x]` F1.4: Review findings in src/gates (2) | done | 1 | `107de486` | $2.7270 |
| 8 | `[x]` F1.8: Review findings in src/state (1) | done | 2 | `f1f86e58` | $1.5904 |
| 9 | `[x]` F1.9: Review findings in tests (4) | done | 3 | `390be2d7` | $5.6413 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### F1.1: Review findings in the repository root (2)

- `tests/operator-docs.test.ts`

`git show 01b80275`

### F1.2: Review findings in src/agents (2)

- `tests/provider.test.ts`

`git show 274fdb13`

### F1.5: Review findings in src/git (1)

- `tests/git-status.test.ts`
- `tests/replan.test.ts`

`git show 388aff9a`

### F1.7: Review findings in src/runner (1)

- `tests/git-status.test.ts`
- `tests/worktree.test.ts`

`git show 04fe83da`

### F1.3: Review findings in src/doctor (1)

- `tests/doctor.test.ts`

`git show 7431f25d`

### F1.6: Review findings in src/process (1)

- `tests/gates.test.ts`

`git show 32e87ba1`

### F1.4: Review findings in src/gates (2)

- `tests/gates.test.ts`

`git show 107de486`

### F1.8: Review findings in src/state (1)

- `tests/lock-partial-write.test.ts`

`git show f1f86e58`

### F1.9: Review findings in tests (4)

- `tests/gates.test.ts`
- `tests/git-status.test.ts`
- `tests/operator-docs.test.ts`

`git show 390be2d7`


## Next

- Nothing outstanding. Review the diff: `git log --oneline`, `docs/adr/`.
