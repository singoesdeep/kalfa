# 0052. Require isolated commits and review evidence for autopilot

- **Status:** accepted
- **Task:** A2
- **Reversal cost:** trivial

## Context
An ordinary run can work in place, skip per-task commits or disable per-attempt artifacts. Autopilot needs a branch tip carrying the work and review findings that it can read across process restarts. A0 provider-failure handling has no committed implementation on the A2 base.

## Decision
Require worktree isolation outside the user checkout, separate branches keyed by run id, and per-task commits. Use the standard artifact store for the chain so review evidence is available even when ordinary runs disable it. Preserve the runner's ceilings and treat its `provider unavailable:` stop reason as the A0 interface. Apply the effective autopilot chain cap after each completed run in the specified stop order. Remove clean worktrees under `isolation.keep: false` once they are no longer needed for follow-up or resume.

## Consequences
Some configurations accepted by standalone runs need an isolation or commit setting changed before starting a chain. Autopilot can write more local artifacts than standalone runs in the same repository. Provider detection and retry remain owned by the runner. A runner ceiling takes precedence over the autopilot cap when it stops a run early.

## Alternatives considered
Silently converting in-place runs to worktrees would change the configured execution environment. Running without review artifacts could mistake missing evidence for convergence. A second provider classifier in the loop would duplicate A0 and would learn about failures only after the runner had acted on them.
