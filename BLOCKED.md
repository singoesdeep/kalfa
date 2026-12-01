# Blocked

Tasks Kalfa would not finish on its own. These need you.

## K3: status liveness, kalfa stop, and an accurate --new note
- **When:** 2026-12-01T20:22:47.889Z
- **Reason:** task cost ceiling $9.00 reached — stopped after 2 attempt(s), before the task passed

```
GATES: all passed on the final attempt.

AGENT (claude:opus):
the agent reached the cost budget it was given (--max-budget-usd) and was stopped — its work is incomplete. The run or task cost ceiling is what set that budget.

FULL EVIDENCE: .kalfa/runs/20261201-223849/artifacts/K3/2/
  (paths are under C:\Users\singo\Desktop\kalfa)
  .kalfa/runs/20261201-223849/artifacts/K3/2/builder.stdout.log
  .kalfa/runs/20261201-223849/artifacts/K3/2/builder.stderr.log
  .kalfa/runs/20261201-223849/artifacts/K3/2/builder.tools.jsonl
  .kalfa/runs/20261201-223849/artifacts/K3/2/builder.report.md

DECISIONS RECORDED: 4 — the worker's own account of its choices.
  On the branch below, under docs/adr/. They are not on the run branch.

ABANDONED WORK: committed to branch kalfa/20261201-223849--K3-blocked
  git log -p kalfa/20261201-223849..kalfa/20261201-223849--K3-blocked
                          see it
  git cherry-pick kalfa/20261201-223849..kalfa/20261201-223849--K3-blocked
                          bring it onto the branch you are on
```

### Replanned after K3 (revision 1)
- **Decided:** K3 ran out of budget, not out of ideas. Its gates passed, but W2 status liveness, W2 kalfa stop and W7 were too much for one $9 task. It is split into K3b (status liveness and the --new note) and K3c (kalfa stop), and each starts from the abandoned branch. K4 drops its dependency on K3 and waits for K3c instead, because they share src/cli/main.ts.
- **split** K3 -> K3b, K3c — K3's gates passed but it hit the $9 task cost cap, so it was too big rather than impossible; liveness plus the --new note and stop each fit a budget on their own, starting from the abandoned branch.
- **remove_dep** K4 no longer depends on K3 — K3 was split and cannot be depended on; K4 needs none of K3's liveness code, only to come after it in src/cli/main.ts.
- **edit** K4 — K4 now depends on K3c (which comes after K3b), so its src/cli/main.ts edits start from the finished status and stop code and do not conflict with them.
- **Revised plan:** committed as `kalfa: replan after K3`; rationale in `.kalfa/runs/20261201-223849/plan.rev-1.md`

## K3c: kalfa stop behind an injectable process-tree kill
- **When:** 2026-12-01T21:08:21.388Z
- **Reason:** reviewer not converging: gates passed on all 3 attempts, and each review blocked on new findings (1, 2, 3), none repeated from an earlier attempt

```
REVIEW NOT CONVERGING: the gates passed on all 3 attempts and every review blocked, each time on findings no earlier attempt had (1, 2, 3 blocking).
  The work may be sound and the reviewer finding ever more edge cases. Read the findings below
  and the evidence before deciding which it is.
  It is already blocking only on 'blocker' findings. Consider narrowing the review with
  agents.reviewer.system_prompt_append, or tightening the task's details, then resume:
  kalfa run --run-id 20261201-223849

GATES: all passed on the final attempt.

REVIEW (codex):
[blocker] (src/runner/stop.ts:118) `processStart <= lockMs + START_TIME_TOLERANCE_MS` accepts a replacement process that starts within two seconds of lock creation, even when Windows supplies a precise creation time. The kill adapter then receives only the PID. If the runner exits after the ownership check, the POSIX adapter can also take a new snapshot of the replacement's tree and send it SIGTERM.
  suggested fix: Record a platform process identity for new locks and carry the verified identity into the kill adapter. Revalidate it before acting on the PID and fail closed when a legacy lock cannot establish ownership.

[blocker] (src/state/lock.ts:96) `renameSync(path, aside)` can rename a live contender's guard. Two callers can both read the same dead holder. After the first caller replaces the stale guard and enters its critical section, the second can rename the first caller's guard and enter too. That restores the race where `stop` can unlink a newly acquired run lock.
  suggested fix: Use a guard recovery protocol that preserves mutual exclusion across concurrent recovery attempts. If safe automatic recovery is unavailable, fail with a bounded timeout and report the stale guard.

[blocker] (tests/stop.test.ts:246) This file is new relative to HEAD, but the task explicitly uses the K3-blocked test file as its starting point. That test asserted `expect(out).toContain(`kalfa run --run-id ${RUN_ID}`)` for a reused PID. The replacement asserts `expect(out).toContain('nothing 

FULL EVIDENCE: .kalfa/runs/20261201-223849/artifacts/K3c/3/
  (paths are under C:\Users\singo\Desktop\kalfa)
  .kalfa/runs/20261201-223849/artifacts/K3c/3/builder.stdout.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/builder.stderr.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/builder.tools.jsonl
  .kalfa/runs/20261201-223849/artifacts/K3c/3/builder.report.md
  .kalfa/runs/20261201-223849/artifacts/K3c/3/diff.patch
  .kalfa/runs/20261201-223849/artifacts/K3c/3/diff.stat.txt
  .kalfa/runs/20261201-223849/artifacts/K3c/3/gates/typecheck.stdout.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/gates/typecheck.stderr.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/gates/test.stdout.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/gates/test.stderr.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/gates/build.stdout.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/gates/build.stderr.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.request.json
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.raw.txt
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.findings.json
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.stdout.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.stderr.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.second.request.json
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.second.raw.txt
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.second.findings.json
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.second.stdout.log
  .kalfa/runs/20261201-223849/artifacts/K3c/3/review.second.stderr.log

WORKER'S FINAL REPORT:
`kalfa stop` now removes a dead runner's lock and checks that the live pid really is the runner before it kills anything. That fixes both review blockers from attempt 2. `npm run typecheck`, `npm test` (593 tests, 33 files) and `npm run build` all passed. I made one change after that run: I converted CRLF line endings back to
```

### Replanned after K3c (revision 2)
- **Decided:** K3c passed its gates on all 3 attempts but never converged in review: it went past the spec into pid-reuse start-time checks and a lock guard-file protocol, and the reviewer found new races in those extras each time. So I rewrote it as K3cb, limited to exactly what the W2 spec says, with those concerns ruled out of scope and to be written fresh, and I dropped K4's dependency on the stop code, which K4 never needed.
- **rewrite** K3c -> K3cb — K3c passed its gates on all 3 attempts but kept adding pid-reuse and guard-file machinery the spec does not ask for, and the reviewer found new races in it each time. K3cb does only what the spec requires, rules those extras out of scope, and records the limitation in an ADR.
- **remove_dep** K4 no longer depends on K3c — followup and the ledger (W4) use none of kalfa stop's code; the edge was never real and would otherwise skip K4-K7.
- **edit** K7 — K7 does not depend on K3cb, so the docs must not claim kalfa stop exists if K3cb does not land.
- **Revised plan:** committed as `kalfa: replan after K3c`; rationale in `.kalfa/runs/20261201-223849/plan.rev-2.md`

## K4: kalfa followup and the committed findings ledger
- **When:** 2026-12-01T21:47:59.994Z
- **Reason:** task cost ceiling $9.00 reached — stopped after 3 attempt(s), before the task passed

```
GATES: all passed on the final attempt.

AGENT (claude:opus):
the agent reached the cost budget it was given (--max-budget-usd) and was stopped — its work is incomplete. The run or task cost ceiling is what set that budget.

FULL EVIDENCE: .kalfa/runs/20261201-223849/artifacts/K4/3/
  (paths are under C:\Users\singo\Desktop\kalfa)
  .kalfa/runs/20261201-223849/artifacts/K4/3/builder.stdout.log
  .kalfa/runs/20261201-223849/artifacts/K4/3/builder.stderr.log
  .kalfa/runs/20261201-223849/artifacts/K4/3/builder.tools.jsonl
  .kalfa/runs/20261201-223849/artifacts/K4/3/builder.report.md

DECISIONS RECORDED: 3 — the worker's own account of its choices.
  On the branch below, under docs/adr/. They are not on the run branch.

ABANDONED WORK: committed to branch kalfa/20261201-223849--K4-blocked
  git log -p kalfa/20261201-223849..kalfa/20261201-223849--K4-blocked
                          see it
  git cherry-pick kalfa/20261201-223849..kalfa/20261201-223849--K4-blocked
                          bring it onto the branch you are on
```

### Not replanned after K4
- max_replans (2) already used in this run. Its dependents are skipped.

## K5: Follow-up convergence: round cap, reopened findings, trend
- **When:** 2026-12-01T21:48:00.751Z
- **Reason:** dependencies not satisfied: K4

## K6: Chain cost budget across follow-up runs
- **When:** 2026-12-01T21:48:00.943Z
- **Reason:** dependencies not satisfied: K5

## K7: Docs: README and operator skill text
- **When:** 2026-12-01T21:48:01.125Z
- **Reason:** dependencies not satisfied: K6
