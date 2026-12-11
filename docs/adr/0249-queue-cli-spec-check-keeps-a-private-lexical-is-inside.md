# 0249. `kalfa queue add --spec` keeps a private lexical `isInside` in `internal/cli` and resolves links with `runner.RealPath`

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
`specProblem` in src/cli/queue.ts imports `isInside` from src/queue/plan-goal.ts:
a purely lexical `path.relative` check, applied to two `realpathSync.native`
results. In Go that function is the unexported `isInside` in
`internal/queue/plangoal.go`. The only exported containment check,
`runner.IsInside`, has a different contract: it canonicalises both paths itself
and returns an error, so it is not a drop-in equivalent. The CLI needed one of:
export a wrapper from `internal/queue`, use the runner's, or keep a copy.

## Decision
`internal/cli/cmd_queue.go` has its own unexported `isInside(root, path)`, a
line-for-line copy of `internal/queue`'s (filepath.Rel; "." is inside; "..",
"../…", an absolute result or a Rel error on another volume are outside).
`specProblem` resolves both the checkout and the target with `runner.RealPath`
(realpathSync.native, ADR 0209) and passes the results to it. An error from
`RealPath` is reported as the refusal text, as the TypeScript's throw becomes
`kalfa: <message>` through `guarded`.

## Consequences
No production package outside `internal/cli` changes, and the CLI does not
import `internal/queue` (and its agent and planning dependencies) only for an
eight-line helper. The cost is two copies of the same lexical rule: a change to
how plan-goal.ts decides containment must be made in both
`internal/queue/plangoal.go` and `internal/cli/cmd_queue.go`.

## Alternatives considered
- Export `queue.IsInside`: one implementation, but it widens `internal/queue`'s
  API for the CLI's sake and pulls that package into the CLI's imports now.
  Reasonable later, when `kalfa auto` imports `internal/queue` anyway.
- `runner.IsInside`: canonicalises again and reports errors differently, so its
  answer on a dangling or cross-volume path is not provably the TypeScript's.
