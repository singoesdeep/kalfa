# 0235. `GoalPlanOutcome` is one struct with a `Kind` string, and `PlanGoal` returns `(GoalPlanOutcome, error)`

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** moderate

## Context
`src/queue/plan-goal.ts` returns a discriminated union:
`planned` (`plan`, `costUsd`, `attempts`), `invalid` (`reason`, `costUsd`) and
`unavailable` (`fatal`, `reason`, `costUsd`). Go has no unions. The task fixed
that the Go type is a struct with a `Kind` field that holds the TypeScript
discriminants verbatim. It left open the rest of the struct, and whether
`PlanGoal` returns an error. `planGoal` can throw: it rethrows anything from
`generatePlan` that is not a `PlanGenerationError`, and `readGoalSpec` calls
`realpathSync.native(root)`, `statSync(real)` and `readFileSync(real)` outside
any `try`.

## Decision
- `GoalPlanOutcome{Kind string; Plan *plan.Plan; CostUsd float64; Attempts int; Reason string; Fatal bool}`.
  `Kind` is `"planned"`, `"invalid"` or `"unavailable"`, also exported as
  the constants `OutcomePlanned`, `OutcomeInvalid` and `OutcomeUnavailable`.
  The fields that belong to the other members are left at their zero values.
  `Plan` is non-nil only for `planned`.
- `PlanGoal(ctx, opts) (GoalPlanOutcome, error)`. The error is what the
  TypeScript throws: an error from the planner's `Invoke`, returned as it is
  (ADR 0227), or a failure to get the worktree's own real path, or to stat
  or read the spec's canonical path after the checks passed. A failure to get
  the spec's own real path is the bare `catch` in the TypeScript and gives the
  `does not exist` outcome, not an error.
- The planner errors are matched with `errors.As`. `*PlannerUnavailableError`
  is tried first, because it also matches `*PlanGenerationError` (ADR 0226).
  Its `Error()` is the reason, and `Failure.Kind == "fatal"` is `Fatal`.
- `PlanGoalOptions{Goal plan.Goal; Cwd string; Config *config.Config; MakePlanner func(config.Agent) agents.Invoker}`.
  The `AbortSignal` is the `ctx`. A nil `MakePlanner` builds
  `agents.NewAgentInvoker(agent, cfg.Pricing)`.
- The spend is counted by a small `Invoker` wrapper that adds `CostUsd` only
  for runs `Invoke` returned without an error, as the TypeScript wrapper
  only counts resolved runs. `planned` reports `GeneratePlan`'s own cost, and
  the other two report the counted spend.
- The spec is decoded with `strings.ToValidUTF8`, as `internal/gc` and
  `internal/git` decode. That is an approximation of `readFileSync(..., 'utf8')`.

## Consequences
- Callers `switch` on `Kind` and read only that member's fields. Nothing
  stops a caller from reading `Attempts` on an `invalid` outcome, which is
  always 0. A wrong-member read is not a compile error, as it would be in
  TypeScript.
- `reflect.DeepEqual` on a whole outcome matches `toEqual` in the tests,
  because the unused fields are always zero.
- The callers (the queue driver, later) must handle the error as the
  TypeScript callers handle the exception, including
  `*agents.ProviderPaused`.
- A spec that is not valid UTF-8 can reach the planner with different text
  from the TypeScript's. `ToValidUTF8` turns a run of invalid bytes into a
  single U+FFFD. Node writes one U+FFFD for each maximal invalid subpart.

## Alternatives considered
- **An interface with one struct per member.** That is closer to a union, but
  the task fixes a single struct with a `Kind` field.
- **Folding thrown errors into an `invalid` outcome.** That would change what
  the queue does with a spawn failure or a paused provider. The TypeScript
  lets those escape.
