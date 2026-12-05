# 0057. Keep saved autopilot settings on resume

- **Status:** accepted
- **Task:** A3
- **Reversal cost:** trivial

## Context
The CLI accepts a plan and limit overrides, and the engine saves those choices when it first creates a chain. The command synopsis leaves open how to combine fresh-chain overrides with `--resume`. Changing limits midway could change the meaning of recorded finding counts and invalidate a prepared follow-up plan.

## Decision
Allow `--plan`, `--max-rounds`, `--fix-severity` and `--max-cost` when starting a chain. Refuse them together with `--resume`, which uses the plan and settings in the checkpoint. Allow configuration selection and output options on either invocation.

## Consequences
Resuming keeps the original chain policy even if the config file has different autopilot defaults. Operators cannot raise a limit or change the initial plan for an existing chain from the command line.

## Alternatives considered
Silently ignoring the flags could make the operator think a new spending limit applied. Applying them would require rules for recomputing counts and handling an already committed follow-up.
