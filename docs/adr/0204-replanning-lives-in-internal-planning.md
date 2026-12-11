# 0204. Replanning and the planner helpers live in a new `internal/planning` package, not in `internal/plan`

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
In the TypeScript, `src/plan/replan.ts` and `src/plan/generate.ts` sit in the
same directory as the plan schema (`src/plan/schema.ts`). GOPORT.md says one Go
package per `src/<dir>`, which would put them in `internal/plan`. That is not
possible. `internal/config` and `internal/state` both import `internal/plan`,
and replanning needs both of them: `config.Config` and `config.Agent` for the
planner agent and the policy, and `state.ReplanChange` and `state.RetiredTask`
for the run record. If `internal/plan` imported them back there would be an
import cycle.

Some of the TypeScript signatures also have no direct Go form. `replanSkipReason`
takes a `Pick<ReplanHost, ...>`, and `ReplanHost` is not ported yet.
`validateRevision` returns a discriminated union. `ReplanInput` has optional
members. `configuredPlannerAgent` treats an omitted `model` and an empty
`model` differently.

## Decision
- A new package, `internal/planning` (package `planning`), ports the
  following:
  - from `src/plan/replan.ts`: `ParseRevisionPayload` (the hand-written
    `RevisionPayloadSchema`), `ReplanAgent`, `ExtractNonGoals`,
    `RemainingTasks`, `ReplanPrompt`, `ValidateRevision`, `RenderRationale`,
    `DescribeChange`, `RevisionPaths`, `WriteRevision`, `LoadRevision` and
    `ReplanSkipReason`;
  - from `src/plan/generate.ts`: `PlannerAgent`, `ConfiguredPlannerAgent`,
    `ExtractJSON` and `PlannerUnavailableMessage`.

  `formatValidationErrors` is not redeclared. The existing
  `validation.FormatValidationErrors` is used.
- The later ports of `requestRevision`, `ReplanHost` and `replanAfterBlock` go
  in `internal/planning`. So does G4's plan generation: `interviewPrompt`,
  `planPrompt`, `askQuestions`, `generatePlan`, `QuestionSchema`,
  `PlanGenerationError` and `PlannerUnavailableError`. `internal/planning` must
  never import `internal/runner` or `internal/board`, because the runner
  imports planning. `ProviderPaused` therefore has to reach `requestRevision`
  from a package below the runner, or through an interface.
- `internal/plan` gains `ParseTask(v, path)`, which is the task validation
  `PlanSchema` runs on each element. It works like the existing `ParseGoal`,
  so that the revision payload can validate its tasks with the same messages
  and paths.
- `internal/spec` (package `spec`) holds `DocsDir`, `PRDPath`, `SPECPath` and
  `ReadSpec`. `replanAfterBlock` calls `ReadSpec`.
- The Go shapes are as follows:
  - `ReplanChange` and `RetiredTask` are aliases of `state.ReplanChange` and
    `state.RetiredTask`.
  - In `ReplanInput`, an empty string or a nil or empty slice is the
    TypeScript's absent optional. The TypeScript reads each of those by
    truthiness or by length, so the two are the same.
  - `ValidateRevision` returns `(Revision, errors string, ok bool)`.
  - `ExtractNonGoals` returns `(string, bool)`.
  - `ConfiguredPlannerAgent(cfg *config.Config, model *string)`. A nil `cfg`
    is an undefined config. A nil `model` is an omitted flag, and a non-nil
    empty one is an explicit `--model ''`.
  - `PlannerAgent(model string)` treats `""` as absent, as
    `...(model ? { model } : {})` does.
  - `ReplanSkipReason(ctx, cfg, store ReplanCounter, reason)` returns `""`
    where the TypeScript returns `undefined`. It reads the abort signal from
    `ctx`, as ADR 0170 does (nil means no signal). It reads the store through
    a two-method interface (`TotalCostUsd`, `ReplanCount`), which
    `*state.StateStore` already satisfies.
  - `WriteRevision` and `LoadRevision` return errors where the TypeScript
    throws. The text after `is not valid JSON: ` is Go's (ADR 0158).
- JSON that reaches a prompt, an error or a file is written through
  `internal/jsstr`, never `encoding/json`'s HTML-escaping output. This covers
  the trigger and remaining tasks in the prompt, the `(from {...})` fragment
  and the `plan.rev-N.json` files.

## Consequences
- There is no import cycle. `internal/planning` imports `config`, `state`,
  `plan`, `jsstr`, `validation` and `types`.
- Where the TypeScript has a single `src/plan`, the port has three packages:
  `plan` for the schema and file formats, `planning` for the agents that write
  plans, and `spec` for the spec documents. Someone looking for
  `src/plan/replan.ts` has to know to look in `planning`. The package doc
  comment says so.
- A cycle is waiting for G4. `spec.ts`'s `generateSpec` uses `extractJson`,
  `PlanGenerationError` and `PlannerUnavailableError`, which now live in
  `internal/planning`, and `internal/planning` will import `internal/spec`
  for `ReadSpec` once `replanAfterBlock` is ported. It does not import it
  yet. So spec generation cannot go in `internal/spec` and import
  `internal/planning`. G4 has to put `generateSpec` (with `specPrompt`,
  `validateSpec` and `writeSpec`, or only the parts that need the planner) in
  `internal/planning`, or move the shared error types into a lower package.
- In Go, an empty `Detail`, `NonGoals` or `repair` cannot be told apart from
  an absent one. The TypeScript cannot tell them apart either, because it
  reads them by truthiness.

## Alternatives considered
- **Put it in `internal/plan`.** This would cause an import cycle with
  `internal/config` and `internal/state`.
- **Move `config.Agent` or the replan record types into `internal/plan`.**
  This would invert the existing package layering, and it would mean changing
  the G1 packages and their ADRs for one consumer.
- **Name it `internal/replan`.** That name is too narrow, because G4's
  planner and interview also belong with `configuredPlannerAgent` and
  `extractJson`.
- **Take a struct host in `ReplanSkipReason`.** Without `ReplanHost` ported,
  any such struct would be invented here and then reshaped later. Positional
  arguments plus a narrow interface match what the function reads.
