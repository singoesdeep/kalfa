# 0234. `GenerateSpec` returns `(GenerateSpecResult, error)` like `GeneratePlan`, and parses the spec payload by hand with zod's messages

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
`generateSpec` resolves to `{ docs, costUsd, attempts }` or throws. Its
options have an optional `maxAttempts` (`?? 3`) and an optional `onAttempt`
whose problems are `undefined` on the first attempt. It validates the
reply with a zod schema (`prd` and `spec`, each a string of at least 50
characters) and turns the issues into repair text with
`${i.path.join('.')}: ${i.message}`. That text is not
`formatValidationErrors`: a root issue has an empty path, so the line is
`: Required`, not `(root): Required`. The Go port has no zod (GOPORT ground
rules), and it had to choose the shapes `GeneratePlan` (T7) already uses or
new ones.

## Decision
- `GenerateSpec(ctx, planner, opts) (GenerateSpecResult, error)`, where
  `GenerateSpecResult{Docs SpecDocuments; CostUsd float64; Attempts int}`.
- `GenerateSpecOptions.MaxAttempts` 0 means 3, and `OnAttempt` receives `""`
  for the TypeScript's `undefined`, as `GenerateOptions` does. The repair is
  held as a `*string`, so an empty `run.error` stays empty in the final
  message instead of becoming `unknown`, as `??` does.
- A provider failure returns `*PlannerUnavailableError` after one invoke
  (ADR 0226). An error from `Invoke` is returned unchanged (ADR 0227). Any
  other failure gets a repair attempt. Running out of attempts returns
  `*PlanGenerationError` with the TypeScript's message and the last output.
- The payload is checked by the unexported `parseSpecPayload`, which uses
  `internal/validation`'s zod messages: `Required` at the root when
  `ExtractJSON` found nothing, `Expected object, received <kind>`, then for
  `prd` and then `spec`: `Required`, `Expected string, received <kind>`, or
  the custom too-short message. Length is counted in UTF-16 units. Unknown
  keys are dropped.
- `ValidateSpec` lowers the SPEC as `toLowerCase` does (U+0130 becomes
  `i` plus U+0307), and checks "success criteria" with ASCII-only case
  folding, as a non-unicode `/i` regexp does. Go's `(?i)` would also fold
  `ſ` to `s`.

## Consequences
- Callers handle spec and plan generation in the same way.
- An explicit `MaxAttempts: 0` cannot express the TypeScript's
  `maxAttempts: 0`, which fails at once with "in 0 attempts:\nunknown".
  Nothing passes 0.
- The payload check must be kept in step with `SpecPayload` by hand.

## Alternatives considered
- **Return the cost and attempts as separate results.** This would not match
  `GeneratePlan` and would make the call sites longer.
- **Use `validation.FormatValidationErrors` for the repair text.** It writes
  `(root)` for an empty path, which would change the prompt bytes the planner
  sees.
