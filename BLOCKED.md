# Blocked

Tasks Kalfa would not finish on its own. These need you.

## A2: Autopilot engine in src/auto: the run, follow-up, next-run loop with stop rules, chain state, resume and report
- **When:** 2026-12-05T20:18:18.301Z
- **Reason:** reviewer not converging: gates passed on all 3 attempts, and each review blocked on new findings (1, 1, 1), none repeated from an earlier attempt

```
REVIEW NOT CONVERGING: the gates passed on all 3 attempts and every review blocked, each time on findings no earlier attempt had (1, 1, 1 blocking).
  The work may be sound and the reviewer finding ever more edge cases. Read the findings below
  and the evidence before deciding which it is.
  It is already blocking only on 'blocker' findings. Consider narrowing the review with
  agents.reviewer.system_prompt_append, or tightening the task's details, then resume:
  kalfa run --run-id 20261205-222731

GATES: all passed on the final attempt.

REVIEW (codex):
[blocker] (src/runner/lanes.ts:268) Parallel autopilot can delete a file in the user's checkout during lane cleanup. `restoreBookkeeping` calls `else if (existsSync(path)) unlinkSync(path);` before the new path checks in `renumberAdrs` run. If the ADR index is untracked in the lane and `docs/adr` redirects into the user's checkout, that unlink removes the user's README.
  suggested fix: Validate every bookkeeping path before reading, restoring, or unlinking it. Add a regression test that exercises lane landing and verifies the user's file survives.

FULL EVIDENCE: .kalfa/runs/20261205-222731/artifacts/A2/3/
  (paths are under C:\Users\singo\Desktop\kalfa)
  .kalfa/runs/20261205-222731/artifacts/A2/3/builder.stdout.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/builder.stderr.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/builder.report.md
  .kalfa/runs/20261205-222731/artifacts/A2/3/diff.patch
  .kalfa/runs/20261205-222731/artifacts/A2/3/diff.stat.txt
  .kalfa/runs/20261205-222731/artifacts/A2/3/gates/typecheck.stdout.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/gates/typecheck.stderr.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/gates/test.stdout.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/gates/test.stderr.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/gates/build.stdout.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/gates/build.stderr.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.request.json
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.raw.txt
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.findings.json
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.stdout.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.stderr.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.second.request.json
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.second.raw.txt
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.second.findings.json
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.second.stdout.log
  .kalfa/runs/20261205-222731/artifacts/A2/3/review.second.stderr.log

WORKER'S FINAL REPORT:
Completed A2 in `src/auto/`. The engine runs stacked worktree branches, applies the documented stop rules, saves resumable chain state, and writes `REPORT.md` with an `auto_end` notification.

Fixed the checkout escape in `src/board/board.ts`, `src/journal/journal.ts`, and `src/adr/adr.ts`. Each writer checks its destination when it writes. Autopilot follow-up output, parallel lanes, and isolated replans also use worktree path checks. The regression tests in `tests/auto.test.ts` confirmed that the previous writers changed the checkout targets and the fixed writers preserved them.

Recorded the refusal policy and the choice to use the input plan’s basename for external replans in `docs/adr/0054-confine-generated-writes-at-their-destination.md`.

`npm.cmd run typecheck`, `npm.cmd run build`, and `git diff HEAD --check` passed. A Node harness passed 93 tests, including all 24 autopilot tests and the legacy-state checks. The standard `npm.cmd test` command remains unverified because esbuild was denied directory access during Vitest startup.

If the worker is right and the blocker above is wrong, the work is on the branch below and only needs bringing over.

DECISIONS RECORDED: 5 — the worker's own account of its choices.
  On the branch below, under docs/adr/. They are not on the run branch.

ABANDONED WORK: committed to branch kalfa/20261205-
```

### Replanning after A2 failed
- the planner did not produce a valid revision in 3 tries. Last problems:
- Fell back to skipping its dependents, as Kalfa did before replanning existed.

## A3: The `kalfa auto` command, status integration and README command row
- **When:** 2026-12-05T20:18:30.151Z
- **Reason:** dependencies not satisfied: A2

## A4: Panel: run the autopilot from the command catalog and show the chain in the Run view
- **When:** 2026-12-05T20:18:30.348Z
- **Reason:** dependencies not satisfied: A3

## A5: Document the autopilot and provider-failure handling
- **When:** 2026-12-05T20:18:30.551Z
- **Reason:** dependencies not satisfied: A3
