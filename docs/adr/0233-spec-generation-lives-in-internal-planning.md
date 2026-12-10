# 0233. Spec generation (`SpecPrompt`, `ValidateSpec`, `GenerateSpec`, `WriteSpec`) lives in `internal/planning`, not `internal/spec`

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** moderate

## Context
`docs/GOPORT.md` maps one TypeScript directory to one Go package, so
`src/spec/spec.ts` would normally be ported whole into `internal/spec`. Only
its reading half is there: `DocsDir`, `PRDPath`, `SPECPath` and `ReadSpec`.
The generating half needs `Answer`, `ExtractJSON`, `PlanGenerationError` and
`PlannerUnavailableError`, which are in `internal/planning`. In the
TypeScript, `spec.ts` imports them from `src/plan/generate.ts`.
`internal/planning` already imports `internal/spec` (`afterblock.go` reads the
spec). If `internal/spec` imported `internal/planning`, Go would reject the
import cycle.

## Decision
- `internal/planning/spec.go` holds `SpecDocuments`, `SpecPrompt`,
  `ValidateSpec`, `GenerateSpecOptions`, `GenerateSpecResult`, `GenerateSpec`
  and `WriteSpec`. Their tests are in `internal/planning/spec_test.go`.
- `internal/spec` stays a leaf with the paths and `ReadSpec`. It must not
  import `internal/planning`.
- `WriteSpec` builds its paths from `spec.DocsDir`, `spec.PRDPath` and
  `spec.SPECPath`, so the paths are defined only once.

## Consequences
- There is no import cycle, and the planner helpers are not duplicated or
  moved.
- `src/spec/spec.ts` is split across two Go packages. Anyone looking for
  `generateSpec` has to look in `internal/planning`. The package comments of
  both packages point to each other.
- Callers that write a spec (the `kalfa spec` command, `kalfa plan`) import
  `internal/planning` for generation and `internal/spec` for reading.

## Alternatives considered
- **Move the planner helpers (`ExtractJSON`, the errors, `Answer`) into
  `internal/spec` or a new shared package.** This moves code that T3 and T7
  already placed (ADR 0204), and makes `internal/planning` depend on a package
  for its own error types. The diff would be larger for no change in
  behaviour.
- **Move `ReadSpec` into `internal/planning` and delete `internal/spec`.**
  This breaks the existing importers of `internal/spec` and goes beyond this
  task's scope.
- **A new `internal/specgen` package.** It would import `internal/planning`
  and work, but it adds a package that holds a single file, when
  `internal/planning` already holds the plan-generation counterpart.
