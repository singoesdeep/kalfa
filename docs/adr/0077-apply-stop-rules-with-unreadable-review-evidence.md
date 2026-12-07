# 0077. Apply stop rules that can be established with unreadable review evidence

- **Status:** accepted
- **Task:** E1.2
- **Reversal cost:** trivial

## Context

Autopilot needs current finding counts to establish convergence or a stall. The round cap and spend cap can be established independently, but evidence collection returned before either cap was evaluated. Treating a default or last recorded count as current could also select the wrong reason.

## Decision

Preserve runner stop reasons and the specified order of the chain stop rules. When evidence collection fails, skip convergence and stall checks, evaluate the round and spend caps, and retain the evidence error as the detail for a cap. Use `followup_failed` with that error when no other established stop reason applies.

## Consequences

A chain can end successfully at a configured limit with an incomplete findings snapshot. The report explains the evidence error, and no new follow-up is planned from that snapshot. A chain with unreadable evidence and room for another round still fails.

## Alternatives considered

Always failing on evidence errors hides established limits. Checking the caps before reading evidence loses the final findings when evidence is readable and changes the precedence of convergence.
