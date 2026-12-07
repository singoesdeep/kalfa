# 0122. Doctor requires the planner's CLI, which is claude when `agents.planner` is unset

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
Q1 asks `kalfa doctor` to report the planner and whether its CLI is on PATH,
and `requiredProviders` to include the planner's provider. With no
`agents.planner`, the planner is the built-in claude planner, so a config whose
builder and reviewer are both codex still calls claude for `kalfa plan`,
`kalfa spec` and replanning. It was ambiguous whether that default should make
the claude CLI required.

## Decision
`requiredProviders(config)` adds `config.agents.planner?.provider ?? 'claude'`.
The config check gains a line `planner   <provider> (<model or default>)`,
showing `claude (default)` when no planner is configured. The line shows the
configured model only; it does not predict the builder-model fallback that
replanning uses.

## Consequences
A codex-only config without `agents.planner` now gets a failing `cli-claude`
check when claude is not on PATH, where before that check was not required.
The fix is to install claude or set `agents.planner` to codex. No existing
doctor test asserted the old behaviour.

## Alternatives considered
- Requiring the planner CLI only when `agents.planner` is set: rejected, the
  default planner is just as much called, and doctor would pass a setup whose
  `kalfa plan` cannot start.
