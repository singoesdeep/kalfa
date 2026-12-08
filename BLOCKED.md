# Blocked

Tasks Kalfa would not finish on its own. These need you.

## T4: internal/state: state dir helpers, redaction, run record types and state.json schema
- **When:** 2026-12-08T13:40:34.638Z
- **Reason:** reviewer could not run: the agent reached the cost budget it was given (--max-budget-usd) and was stopped — its work is incomplete. The run or task cost ceiling is what set that budget.

```
GATES: all passed on the final attempt.

FULL EVIDENCE: .kalfa/runs/20261208-151318/artifacts/T4/1/
  (paths are under C:\Users\singo\Desktop\kalfa)
  .kalfa/runs/20261208-151318/artifacts/T4/1/builder.stdout.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/builder.stderr.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/builder.tools.jsonl
  .kalfa/runs/20261208-151318/artifacts/T4/1/builder.report.md
  .kalfa/runs/20261208-151318/artifacts/T4/1/diff.patch
  .kalfa/runs/20261208-151318/artifacts/T4/1/diff.stat.txt
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/typecheck.stdout.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/typecheck.stderr.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/test.stdout.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/test.stderr.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/build.stdout.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/build.stderr.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/gofmt.stdout.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/gofmt.stderr.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/go-vet.stdout.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/go-vet.stderr.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/go-test.stdout.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/gates/go-test.stderr.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/review.request.json
  .kalfa/runs/20261208-151318/artifacts/T4/1/review.stdout.log
  .kalfa/runs/20261208-151318/artifacts/T4/1/review.stderr.log

WORKER'S FINAL REPORT:
I've ported T4 as the new Go package `internal/state`. `go vet ./...`, `go test ./...` and `node scripts/gofmt-check.mjs` pass on the final tree. `npm run typecheck`, `npm run build` and `npm test` (1386 passed, 5 skipped) also pass; they ran before my last edits, which touched only Go files and ADRs. The changes are staged but not committed. I made a commit first and then undid it, because the runner makes the task commit itself.

## What changed
- **`dir.go`**: `StateDir`, `EnsureStateDir` (writes the same `.gitignore` body as the TypeScript and repairs one that doesn't ignore `*`), `RunDir`, `IsStatePath` (accepts both slash styles on every OS), `IsStateEntry` (raw git paths, `/` only) and `RepoRelative`. `RepoRelative` always outputs `/`, returns `""` for the same directory and returns the absolute path across Windows drives, as Node does.
- **`redact.go`**: `NewRedactor(patterns, env)`, `Redact`, `RedactWithCoverage` and `InvalidPatterns`. All six built-in patterns work in Go's regex engine (RE2) without changes, so none needed a rewrite. The environment is passed in `os.Environ()` form, because its order decides which label wins when two secrets are equal.
- **`types.go`**: `RunRecord`, `TaskRecord`, `AttemptRecord`, `GateResult`, `ReplanRecord` and related types, `TaskStatus`, `Phase` with its labels, and `CostQuality`/`CostQualityOf`.
  - JSON keys come out in the schema's order.
  - Fields the TypeScript passes through unchecked are kept in an `Extra` map and written

If the worker is right and the blocker above is wrong, the work is in the stash below and only needs committing.

DECISIONS RECORDED: 3 — the worker's own account of its choices.
  In the stash below, under docs/adr/. They are not in your tree.

ABANDONED WORK: parked in stash f53694a743d90d113eac8d289f3bc4deb41caa38
  git stash list          find it
  git stash apply f53694a743d90d113eac8d289f3bc4deb41caa38
                          bring it back into the working tree
```

## T5: internal/state: StateStore with atomic writes, cost totals and chain cost
- **When:** 2026-12-08T13:40:34.865Z
- **Reason:** dependencies not satisfied: T4

## T6: internal/state: run lock with exclusive acquire and liveness checks
- **When:** 2026-12-08T13:40:35.046Z
- **Reason:** dependencies not satisfied: T4

## T7: internal/journal: events, journal file, redaction and one-line event descriptions
- **When:** 2026-12-08T13:40:35.215Z
- **Reason:** dependencies not satisfied: T4

## T8: internal/plan: findings ledger and queue file schemas, read/write and queue lock
- **When:** 2026-12-08T13:40:35.381Z
- **Reason:** dependencies not satisfied: T6

## T9: internal/state: chain state and queue state readers/writers
- **When:** 2026-12-08T13:40:35.552Z
- **Reason:** dependencies not satisfied: T5, T8

## T12: Go parity tests against testdata/parity goldens
- **When:** 2026-12-08T14:07:08.435Z
- **Reason:** dependencies not satisfied: T5, T7, T9
