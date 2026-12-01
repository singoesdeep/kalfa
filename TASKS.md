# Tasks

Written by Kalfa. Regenerated on every status change — edits here are lost.

**Goal:** Fix the seven Kalfa weaknesses specified in docs/SPEC.md (W1–W7: real regression tests in the contract, status liveness and kalfa stop, ADR reference rewriting on renumber, kalfa followup with a committed findings ledger, follow-up convergence caps, chain cost budget, accurate --new note) plus docs, keeping old run state loadable and resumable.

**Run:** `20261201-223849` · branch `kalfa/20261201-223849` · started 2026-12-01T19:38:49.344Z
**Finished:** 2026-12-01T21:48:01.317Z

4/10 done · 3 blocked · 3 skipped · ~$40.3681

> Costs marked `~` include ESTIMATES: codex reports tokens, not dollars,
> and Kalfa priced them from a table (`pricing` in kalfa.yaml). Not a bill.

Up to 2 tasks run at once, each in its own worktree, and land on the
run branch one at a time. This board is rewritten at every landing, block and skip;
`kalfa status` is live.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` K1: Contract: require regression tests on the real code path | done | 1 | `39ef40d2` | $0.5851 |
| 2 | `[x]` K2: ADR renumbering rewrites references and records the map | done | 3 | `4d72f12d` | $5.6507 |
| 3 | `[x]` K3b: status liveness and an accurate --new note | done | 1 | `7f2b00e9` | $2.1478 |
| 4 | `[x]` K3cb: kalfa stop: spec-minimal, behind an injectable process-tree kill | done | 2 | `df87f9b8` | $3.5215 |
| 5 | `[!]` K4: kalfa followup and the committed findings ledger | blocked | 3 | — | $9.0257 |
| 6 | `[-]` K5: Follow-up convergence: round cap, reopened findings, trend | skipped | 0 | — | $0.0000 |
| 7 | `[-]` K6: Chain cost budget across follow-up runs | skipped | 0 | — | $0.0000 |
| 8 | `[-]` K7: Docs: README and operator skill text | skipped | 0 | — | $0.0000 |
| 9 | `[!]` K3: status liveness, kalfa stop, and an accurate --new note | blocked, replanned (rev 1) | 2 | — | $9.1366 |
| 10 | `[!]` K3c: kalfa stop behind an injectable process-tree kill | blocked, replanned (rev 2) | 3 | — | $8.9936 |

## Plan revised

A task blocked and the planner was consulted to revise what had not run yet.
Done tasks were never touched. Each change and its stated reason:

### Revision 1 — after K3 blocked

K3 ran out of budget, not out of ideas. Its gates passed, but W2 status liveness, W2 kalfa stop and W7 were too much for one $9 task. It is split into K3b (status liveness and the --new note) and K3c (kalfa stop), and each starts from the abandoned branch. K4 drops its dependency on K3 and waits for K3c instead, because they share src/cli/main.ts.

- **split** K3 -> K3b, K3c — K3's gates passed but it hit the $9 task cost cap, so it was too big rather than impossible; liveness plus the --new note and stop each fit a budget on their own, starting from the abandoned branch.
- **remove_dep** K4 no longer depends on K3 — K3 was split and cannot be depended on; K4 needs none of K3's liveness code, only to come after it in src/cli/main.ts.
- **edit** K4 — K4 now depends on K3c (which comes after K3b), so its src/cli/main.ts edits start from the finished status and stop code and do not conflict with them.

Plan: `.kalfa/runs/20261201-223849/plan.rev-1.json` · rationale: `.kalfa/runs/20261201-223849/plan.rev-1.md` · $0.8206

```
note:     K3b carries the most — 5 tasks would be skipped
if it blocked. Worth being sure they all really need it.
note:     3 dependencies connect tasks that share no declared files:
K4 <- K2   (src/followup/followup.ts, src/followup/ledger.ts, src/cli/main.ts, src/plan/schema.ts, tests/followup.test.ts vs src/runner/lanes.ts, src/runner/runner.ts, src/adr/adr.ts, tests/adr-renumber.test.ts)
K7 <- K1   (README.md, src/config/templates.ts vs src/prompts/contract.ts, tests/contract.test.ts)
K7 <- K6   (README.md, src/config/templates.ts vs src/runner/runner.ts, src/state/schema.ts, src/config/schema.ts, src/cli/main.ts, src/board/board.ts, tests/ceiling.test.ts)
That can be legitimate — a task may import what an earlier one
wrote without touching its files — but it is where an invented
dependency shows up.
```

### Revision 2 — after K3c blocked

K3c passed its gates on all 3 attempts but never converged in review: it went past the spec into pid-reuse start-time checks and a lock guard-file protocol, and the reviewer found new races in those extras each time. So I rewrote it as K3cb, limited to exactly what the W2 spec says, with those concerns ruled out of scope and to be written fresh, and I dropped K4's dependency on the stop code, which K4 never needed.

- **rewrite** K3c -> K3cb — K3c passed its gates on all 3 attempts but kept adding pid-reuse and guard-file machinery the spec does not ask for, and the reviewer found new races in it each time. K3cb does only what the spec requires, rules those extras out of scope, and records the limitation in an ADR.
- **remove_dep** K4 no longer depends on K3c — followup and the ledger (W4) use none of kalfa stop's code; the edge was never real and would otherwise skip K4-K7.
- **edit** K7 — K7 does not depend on K3cb, so the docs must not claim kalfa stop exists if K3cb does not land.

Plan: `.kalfa/runs/20261201-223849/plan.rev-2.json` · rationale: `.kalfa/runs/20261201-223849/plan.rev-2.md` · $0.4863

```
note:     K2 carries the most — 4 tasks would be skipped
if it blocked. Worth being sure they all really need it.
note:     3 dependencies connect tasks that share no declared files:
K4 <- K2   (src/followup/followup.ts, src/followup/ledger.ts, src/cli/main.ts, src/plan/schema.ts, tests/followup.test.ts vs src/runner/lanes.ts, src/runner/runner.ts, src/adr/adr.ts, tests/adr-renumber.test.ts)
K7 <- K1   (README.md, src/config/templates.ts vs src/prompts/contract.ts, tests/contract.test.ts)
K7 <- K6   (README.md, src/config/templates.ts vs src/runner/runner.ts, src/state/schema.ts, src/config/schema.ts, src/cli/main.ts, src/board/board.ts, tests/ceiling.test.ts)
That can be legitimate — a task may import what an earlier one
wrote without touching its files — but it is where an invented
dependency shows up.
```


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

### K3b: status liveness and an accurate --new note

- `tests/run-note.test.ts`
- `tests/status-liveness.test.ts`

`git show 7f2b00e9`

### K3cb: kalfa stop: spec-minimal, behind an injectable process-tree kill

- `tests/stop.test.ts`

`git show df87f9b8`

### K4: kalfa followup and the committed findings ledger

- `tests/artifacts.test.ts`
- `tests/followup.test.ts`

(not landed — the work is on `kalfa/20261201-223849--K4-blocked`)

### K3: status liveness, kalfa stop, and an accurate --new note

- `tests/run-note.test.ts`
- `tests/status-liveness.test.ts`
- `tests/stop.test.ts`

(not landed — the work is on `kalfa/20261201-223849--K3-blocked`)

### K3c: kalfa stop behind an injectable process-tree kill

- `tests/stop.test.ts`

(not landed — the work is on `kalfa/20261201-223849--K3c-blocked`)


## Needs you

### K4: kalfa followup and the committed findings ledger

- **Status:** blocked
- **Reason:** task cost ceiling $9.00 reached — stopped after 3 attempt(s), before the task passed
- **Last attempt:** the worker did not complete
- **Decisions recorded:** 3 — its own account of why, on the branch below
- **Abandoned work:** committed to branch `kalfa/20261201-223849--K4-blocked` — `git log -p kalfa/20261201-223849..kalfa/20261201-223849--K4-blocked` to read it, `git cherry-pick kalfa/20261201-223849..kalfa/20261201-223849--K4-blocked` to bring it over

### K5: Follow-up convergence: round cap, reopened findings, trend

- **Status:** skipped
- **Reason:** dependencies not satisfied: K4

### K6: Chain cost budget across follow-up runs

- **Status:** skipped
- **Reason:** dependencies not satisfied: K5

### K7: Docs: README and operator skill text

- **Status:** skipped
- **Reason:** dependencies not satisfied: K6

### K3: status liveness, kalfa stop, and an accurate --new note

- **Status:** blocked
- **Reason:** task cost ceiling $9.00 reached — stopped after 2 attempt(s), before the task passed
- **Last attempt:** the worker did not complete
- **Decisions recorded:** 4 — its own account of why, on the branch below
- **Abandoned work:** committed to branch `kalfa/20261201-223849--K3-blocked` — `git log -p kalfa/20261201-223849..kalfa/20261201-223849--K3-blocked` to read it, `git cherry-pick kalfa/20261201-223849..kalfa/20261201-223849--K3-blocked` to bring it over

### K3c: kalfa stop behind an injectable process-tree kill

- **Status:** blocked
- **Reason:** reviewer not converging: gates passed on all 3 attempts, and each review blocked on new findings (1, 2, 3), none repeated from an earlier attempt
- **Last attempt:** 3 blocking review findings
- **Decisions recorded:** 3 — its own account of why, on the branch below
- **Abandoned work:** committed to branch `kalfa/20261201-223849--K3c-blocked` — `git log -p kalfa/20261201-223849..kalfa/20261201-223849--K3c-blocked` to read it, `git cherry-pick kalfa/20261201-223849..kalfa/20261201-223849--K3c-blocked` to bring it over


## Next

- `kalfa run --run-id 20261201-223849` — retry what is unfinished; done tasks are skipped
- This run was replanned: a resume follows `.kalfa/runs/20261201-223849/plan.rev-2.json`, not `kalfa.plan.json`. To change the plan by hand, start a new run
