# 0226. `*PlannerUnavailableError` matches `*PlanGenerationError` through an `As` method, not by embedding

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** moderate

## Context
In `src/plan/generate.ts`, `PlannerUnavailableError extends PlanGenerationError`.
Callers rely on that: `src/queue/plan-goal.ts` tests
`instanceof PlannerUnavailableError` first and then
`instanceof PlanGenerationError`, and `src/cli/program.ts` catches every
planner failure with `instanceof PlanGenerationError` alone.
Go has no subclassing, so the port had to choose how `errors.As` sees one
type as the other. The task fixed both structs' fields:
`PlanGenerationError{Message, LastOutput string}` and
`PlannerUnavailableError{Provider string; Failure types.ProviderFailure; LastOutput string}`.

## Decision
- Both are returned as pointers (`*PlanGenerationError`, `*PlannerUnavailableError`),
  never as a typed nil. `(*PlanGenerationError).Error()` is `Message`, and
  `(*PlannerUnavailableError).Error()` is
  `PlannerUnavailableMessage(Provider, Failure)`.
- `*PlannerUnavailableError` has an `As(target any) bool` method. When the
  target is a `**PlanGenerationError`, it stores a new
  `&PlanGenerationError{Message: e.Error(), LastOutput: e.LastOutput}` and
  returns true. For any other target it returns false.
- So `errors.As(err, &gen)` with `gen *PlanGenerationError` matches every
  planner failure, as `instanceof PlanGenerationError` does.
  `errors.As(err, &unavailable)` matches only a provider failure. A plain
  `*PlanGenerationError` never matches `*PlannerUnavailableError`.

## Consequences
- The two structs keep exactly the fields later tasks expect, with no
  embedded `PlanGenerationError` that would add a promoted `Message` and
  hide `LastOutput` behind two names.
- The `*PlanGenerationError` that `errors.As` gives you for an unavailable
  planner is a copy, built at match time. Changing it does not change the
  original error, and two `errors.As` calls give two different pointers.
  Nothing in the TypeScript mutates these errors, so nothing depends on that.
- A type switch or `err.(*PlanGenerationError)` assertion does not see a
  `*PlannerUnavailableError`. Callers must use `errors.As`, and must test for
  `*PlannerUnavailableError` first when they handle the two differently.

## Alternatives considered
- **Embed `PlanGenerationError` in `PlannerUnavailableError`.** Embedding
  alone does not make `errors.As` match the outer type for a `**PlanGenerationError`
  target. It would still need an `As` or `Unwrap` method, and it changes the
  struct shape the task fixed.
- **`Unwrap() error` returning a `*PlanGenerationError`.** This also works with
  `errors.As`, but it also makes `errors.Is` and error-chain printing treat the
  generation error as a cause. It is not a cause: it is the same failure seen
  as its base class.
- **An interface (`interface{ planGenerationError() }`) that both implement.**
  Callers would match an interface instead of the `*PlanGenerationError` type the
  task names, and could not read `LastOutput` without a second assertion.
