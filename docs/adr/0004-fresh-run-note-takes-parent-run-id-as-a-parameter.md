# 0004. The fresh-run note takes the parent run id as a parameter, not from the plan schema

- **Status:** accepted
- **Task:** K3b
- **Reversal cost:** trivial

## Context
W7 says the `--new` note must call the run a follow-up "when the current plan's
`parentRunId` equals the previous run". The plan schema has no `parentRunId`: adding it is
W4's job, and this task was told not to touch `src/plan/schema.ts`. `PlanSchema` is
`.strict()`, so a plan file carrying `parentRunId` does not load today at all.

## Decision
`freshRunNote(previous, plan, parentRunId?)` in `src/cli/run-note.ts` takes the parent run
id as an optional third argument. `kalfa run` (`src/cli/main.ts`) calls it with two
arguments for now. The note:
- says "follow-up of run <prev>" when `parentRunId === previous.runId`;
- otherwise, when no task id of the previous run is in the plan, says it is a new plan with
  no overlapping tasks and names the previous run;
- says "will redo them" only for tasks that were `done` in the previous run and whose ids
  are in the current plan, and lists those ids;
- says "nothing will be redone" when ids overlap but none of them were done.

When it is printed is unchanged: no `--run-id` given and the previous run is finished.

## Consequences
The follow-up branch is tested but unreachable from the CLI until W4 adds
`parentRunId` to the plan schema; W4 must then pass `plan.parentRunId` at the single call
site in `src/cli/main.ts`. Nothing here depends on the field's eventual shape beyond it
being a run id string.

## Alternatives considered
Adding the optional field to the schema here (what the abandoned K3 did): explicitly out
of scope for this task. Reading `parentRunId` off the raw plan JSON in `main.ts`: the
strict schema rejects such a plan before that point, so it would be dead code with a
second plan parser.
