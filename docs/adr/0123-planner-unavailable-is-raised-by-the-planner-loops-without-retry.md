# 0123. Planner loops stop on the first provider failure, and the replan planner carries its provider name

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
docs/QUEUE.md Q1 says a planner provider failure is reported as
`planner unavailable: <provider>: <message>`, not as "did not produce a valid
revision". `generatePlan`, `askQuestions`, `generateSpec` and `requestRevision`
each treated any failed run as a reason to retry with a repair prompt.
`requestRevision` took `Pick<AgentInvoker, 'invoke'>` and the runner handed it
the provider-wait wrapper, which exposed only `label` and `invoke`, so the
provider name was not reachable where the message is built.

## Decision
- `src/plan/generate.ts` exports `plannerUnavailableMessage(provider, failure)`
  and `PlannerUnavailableError extends PlanGenerationError` (fields `provider`,
  `failure`; `lastOutput` is the run's text).
- `generatePlan`, `askQuestions` and `generateSpec` throw it on the first run
  that carries `providerFailure`, fatal or transient. No repair retry. A failed
  run without `providerFailure` keeps the existing repair path.
- `requestRevision` returns `{ error: plannerUnavailableMessage(...) }` on the
  first such run. Its planner parameter, and `ReplanHost.planner`, now require
  `provider`. `ProviderWait.wrap` passes `agent.provider` through.
- `ProviderPaused` handling is unchanged.

## Consequences
- `kalfa plan` and `kalfa spec` print the new message, since they already
  print `PlanGenerationError` messages. They skip `.kalfa/last-plan-attempt.txt`
  when the output is empty.
- In a run, the provider-wait wrapper still handles provider failures first.
  It waits on transient ones and throws `ProviderPaused` with its own
  `provider unavailable: ...` reason. So the `requestRevision` branch only runs
  for planners that are not wrapped.
- A stub planner passed to `requestRevision` must now carry `provider`.

## Alternatives considered
- Retrying a transient planner failure inside these loops. Rejected: the task
  asks for an immediate stop for either kind, and waiting is the provider-wait
  layer's job (ADR 0050).
- Looking up the provider from config inside `requestRevision`. Rejected: the
  invoker already knows its provider, and config is not passed to that function.
