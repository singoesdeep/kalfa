# 0062. Describe autopilot option constraints in the catalog

- **Status:** accepted
- **Task:** A4
- **Reversal cost:** trivial

## Context

The panel renders its forms from catalog data. Autopilot introduces a cost
ceiling that accepts fractions and a resume flag that conflicts with plan and
limit overrides under ADR 0057. ADR 0060 excluded the whole command until A4.

## Decision

Supersede ADR 0060 and add autopilot as a dangerous, mutating job using the
detached run lifecycle from ADR 0027. Exclude only its JSONL option, as for
`run`. Enable finite fractional values for the cost ceiling and declare the
resume conflicts as option metadata. Validate both in the generic form and
in the server's argv builder.

## Consequences

The console shows prose and accepts fractional USD limits. The browser
prevents conflicting submissions and the API refuses them before spawn.
Changes to CLI option conflicts must be reflected in the catalog.

## Alternatives considered

Rounding costs to whole dollars would change the CLI's semantics. Passing
cost as free text or leaving conflicts to the spawned CLI would let invalid
input reach a job. Command-specific form code would duplicate catalog logic.
