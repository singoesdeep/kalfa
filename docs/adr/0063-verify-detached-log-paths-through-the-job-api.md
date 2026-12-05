# 0063. Verify detached log paths through the job API

- **Status:** accepted
- **Task:** A4
- **Reversal cost:** trivial

## Context

The operator documentation check expects a literal `run` filename template in
the server source. A4 uses the same detached lifecycle for `run` and `auto`,
with different filenames in the same directory.

## Decision

Check that the operator documentation names the log path for each command.
Use the job API tests to verify the exact paths and the contents written to
those files when confirmed jobs start with a fake child process.

## Consequences

Both documented filenames have behavioral coverage. That coverage requires a
local HTTP server and a writable temporary directory. Changes to the log
directory or naming convention require updating the documentation and job
tests together.

## Alternatives considered

Checking two literal filename templates would couple the documentation test to
how the shared detached job code builds the same paths.
