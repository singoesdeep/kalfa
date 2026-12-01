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
