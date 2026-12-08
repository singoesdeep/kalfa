# 0121. `kalfa plan` and `kalfa spec` read only the default kalfa.yaml, with no `--config` option

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
`agents.planner` lives in kalfa.yaml, but `kalfa plan` and `kalfa spec` never
loaded a config and have no `--config` option, unlike `kalfa run` and
`kalfa doctor` (`-c`). The task fixed the planner clamp (read-only) and that a
config that fails to load fails the command; it did not say which config file
plan and spec should read, or whether they should gain a way to name one.

## Decision
`kalfa plan` and `kalfa spec` read only the default config path,
`findConfigPath(cwd)` (kalfa.yaml, then kalfa.yml). They gain no `--config`
flag. No file there: `configuredPlannerAgent(undefined, --model)`, which is
exactly `plannerAgent(--model)` as before. A file that loads:
`configuredPlannerAgent(config, --model)` and the config's `pricing`. A file
that exists but fails to load: exit 1 with the `ConfigError` message, through
`fail()`, before any agent is called.

## Consequences
A repository with a broken kalfa.yaml can no longer run `kalfa plan` or
`kalfa spec` until it is fixed, where before they ignored the file. A config
named by `kalfa run -c other.yaml` is not seen by plan/spec; their planner
comes from kalfa.yaml/kalfa.yml only. The read-only clamp cannot be lifted
from config.

## Alternatives considered
- Adding `--config` to plan and spec: rejected as out of scope for Q1, which
  adds no flags; a later task can add it without changing this behaviour for
  the default path.
- Reading the config `kalfa run` last used (from run state): rejected, plan
  and spec run before any run exists, and the result would depend on history.
