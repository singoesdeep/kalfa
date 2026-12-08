# 0142. Autopilot reloads the config file at the start of each round and keeps the last configuration that loaded

- **Status:** accepted
- **Task:** T12
- **Reversal cost:** moderate

## Context
QUEUE.md Q5 asks each autopilot round to reload `kalfa.yaml` from the
checkout, keep the previous configuration when the file no longer loads, and
let the command-line settings win. Several points were open: how
`runAutopilot` knows whether there is a file to reload (callers, including
most tests, hand it an in-memory config), where in a round the reload
happens, what "previous configuration" means after several reloads, and what
to do with an edit that still parses but breaks autopilot's own preconditions
(worktree isolation, commits on run branches), which are only checked when a
chain starts.

## Decision
- `AutopilotOptions.configPath` carries the explicit `-c` path. Once per
  invocation, before anything else, `runAutopilot` decides to reload when
  `configPath` is set or a default config (`findConfigPath(cwd)`) exists in
  the checkout. Otherwise it never reloads and uses `opts.config` throughout.
- When reloading, every iteration of `advance()` calls
  `loadConfig(cwd, opts.configPath)` first, right after creating the round's
  journal and before any per-round use of the config. `cwd` is the user's
  checkout, never the round's worktree. A resumed invocation reloads too.
- A config that loads replaces the one in use for that round and everything
  after it in this invocation: the round's Runner (agents, gates, policy),
  its notify calls, worktree cleanup, the next round's worktree path, and the
  chain-end notify and gc.
- A config that throws, or that loads but no longer meets autopilot's
  requirements (treated as a load failure with the requirement message as the
  problem), leaves the last configuration that loaded in use. It prints
  `kalfa.yaml no longer loads: <problem>; keeping the configuration the chain
  started with` and journals `config_reload_failed` `{path, problem}` on the
  round's journal.
- Autopilot settings (`max_rounds`, `fix_severity`, `stall_rounds`,
  `max_cost_usd`) are computed once at chain start from `config.autopilot`,
  the command-line settings and `policy.max_chain_cost_usd`, saved in chain
  state, and never recomputed from a reloaded file. The branch template and
  `followup_max_findings_per_task` also stay as saved.
- The CLI passes `configPath` both to a plain chain and to each chain a queue
  runs, so queued chains reload per round as well as per goal.

## Consequences
- An operator can switch the builder (or gates, notify, ...) mid-chain by
  editing `kalfa.yaml`; the change applies from the next round.
- Editing `autopilot:` in the file mid-chain has no effect on a running
  chain, even for keys the command line did not set. This is simpler and
  matches "computed once at chain start", but may surprise someone who
  expects a new `max_rounds` in the file to apply.
- `observability.redact_patterns` stays as loaded at invocation start: the
  redactor is built once per invocation.
- The printed message says "the configuration the chain started with" even
  when an earlier round already reloaded an edit; what is kept is the last
  configuration that loaded. The wording is the spec's.
- A test that writes a `kalfa.yaml` into its temp repo while passing a
  different in-memory config to `runAutopilot` now gets the file's config
  from round 0 on.

## Alternatives considered
- Reload only when `-c` was given: the default `kalfa.yaml` is the common
  case and the one Q5 describes.
- Always reload: would break callers that pass an in-memory config with no
  file on disk.
- Fall back to the config the invocation started with on every failure,
  rather than the last one that loaded: would silently undo a good edit when
  a later edit is broken.
- Re-derive autopilot settings from the reloaded file for keys the command
  line did not set: the task says never to recompute them, and saved chain
  state would no longer describe the chain's limits.
