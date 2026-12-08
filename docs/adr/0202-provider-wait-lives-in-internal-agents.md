# 0202. `ProviderWait` lives in `internal/agents`, not `internal/runner`

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
In the TypeScript, `ProviderWait`, `ProviderPaused`, `ProviderClock` and
`ProviderEvent` are in `src/runner/provider-wait.ts`. They are not used by the
runner alone: `src/plan/replan.ts` catches `ProviderPaused` to tell a provider
stop apart from a planner error.

The Go package graph does not allow the TypeScript's placement. Replanning
cannot live in `internal/plan`, because `internal/config` and `internal/state`
import `internal/plan`; it lives in `internal/planning`. `internal/runner`
imports `internal/planning`. If `ProviderWait` were in `internal/runner`,
`internal/planning` would have to import `internal/runner` to name
`ProviderPaused`, and that is a cycle.

## Decision
`src/runner/provider-wait.ts` is ported to `internal/agents/providerwait.go`:
`ProviderClock`, `ProviderEvent`, `ProviderPaused`, `ProviderWait`,
`NewProviderWait`, and `ProviderWait`'s `IsWaiting`, `Reason`, `Check` and
`Wrap`. `Wrap` returns an `agents.Invoker`, the seam from ADR 0170.

`internal/agents` imports `internal/state` for `*state.Redactor`. Neither
`internal/runner` nor `internal/planning` nor `internal/journal` is imported by
`internal/agents`; both `internal/runner` and `internal/planning` import
`internal/agents` for the wait and its error.

## Consequences
- Every package that drives an agent, the runner and the replan planner alike,
  reaches `ProviderPaused` through the package that already holds the
  `Invoker` seam, `ProviderUnavailablePrefix` and `ProviderResetAt`.
- `internal/state` may never import `internal/agents`: that would close the
  cycle `agents -> state -> agents`. A state helper that needs a provider
  concept has to take it as a plain value.
- `internal/agents` now carries runner policy (the backoff schedule and the
  wait limit), which is not about talking to a CLI. Someone looking for the
  backoff in `internal/runner` will not find it there; the file header points
  here.

## Alternatives considered
- **`internal/runner`**, as in the TypeScript: creates the
  `planning -> runner -> planning` cycle described above.
- **A new `internal/providerwait` package** imported by both runner and
  planning: avoids the cycle and keeps `internal/agents` free of runner
  policy, but adds a package for one file whose every dependency is already in
  `internal/agents`. Rejected as more structure than the problem needs.
- **`internal/planning`**: the runner already imports it, so no cycle, but the
  wait has nothing to do with planning and the runner is its main user.
