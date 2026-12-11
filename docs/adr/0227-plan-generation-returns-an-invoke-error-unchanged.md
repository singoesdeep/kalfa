# 0227. `GeneratePlan` and `AskQuestions` return an error from `Invoke` unchanged

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
In the TypeScript, `planner.invoke` either resolves to an `AgentRun` (failures
are reported in `ok`, `error` and `providerFailure`) or rejects. `askQuestions`
and `generatePlan` have no `try`, so a rejection propagates to their caller
untouched. In Go, `agents.Invoker.Invoke` returns `(types.AgentRun, error)`.
The non-nil error is how a rejection arrives, for example a
`*agents.ProviderPaused` from the provider wait or a spawn failure. ADR 0170
says that error is exactly what the TypeScript `invoke` would reject with.
The port had to decide what the planning functions do with it.
`RequestRevision` (`internal/planning/request.go`) turns it into result
fields, because `requestRevision` in `src/plan/replan.ts` wraps
`planner.invoke` in a `try`/`catch`. These two functions do not catch it.

## Decision
When `Invoke` returns a non-nil error, `AskQuestions` and `GeneratePlan` return
it as it is, with no wrapping. `GeneratePlan` returns a zero `GenerateResult`,
and `AskQuestions` returns nil questions and a cost of 0. No retry is
attempted, and `OnAttempt` has already been called for that attempt, as in the
TypeScript. The error is not turned into a `*PlanGenerationError`.

## Consequences
- Callers can use `errors.As` for `*agents.ProviderPaused` (and anything else
  the invoker reports) exactly as they would after calling `Invoke` directly.
  This matches the rejection propagating in the TypeScript.
- Such an error does not match `*PlanGenerationError`. A caller that wants to
  report "the planner failed" for every error must handle both kinds. The
  TypeScript callers already do: `src/cli/program.ts` and
  `src/queue/plan-goal.ts` handle `PlanGenerationError` and rethrow anything
  else.
- The cost of runs from earlier attempts is lost with the error, as it is
  when the TypeScript promise rejects.

## Alternatives considered
- **Wrap it in a `*PlanGenerationError`.** Callers would then see two kinds of
  failure as one, and the wait's `ProviderPaused` would need an `Unwrap` to
  stay reachable. The TypeScript does not do this either.
- **Treat it as a failed run (`ok: false`) and repair.** That retries a spawn
  failure or a deliberate pause three times, which the TypeScript never does.
