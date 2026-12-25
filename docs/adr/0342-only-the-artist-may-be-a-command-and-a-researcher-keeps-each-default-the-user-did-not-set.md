# 0342. Only the artist may be a command, and a researcher keeps each default the user did not set

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context

`agents.artist` and `agents.researcher` join the config. The task fixed the
claude researcher's defaults, but not what happens when the user sets some of
its tool lists, when the builder is not claude, or when the researcher is
codex. `capabilities` has to tell an absent list from an empty one, which
ADR 0335 deliberately does not do for a gate's `outputs`.

## Decision

- The allowed providers are an argument of the agent parser. `Providers`,
  `ParseAgent` and every role but the artist keep claude and codex. A `command`
  key on another provider is an issue at that key, and provider `command`
  requires both `command` and `capabilities`, which may be empty.
- `capabilities` is a slice with `omitzero`, like `allowed_tools`: nil is
  absent and `[]` is none.
- A claude or codex artist goes through `ApplyBuilderDefaults`: it gets the
  defaults a builder gets, not the values the configured builder has.
- `ApplyResearcherDefaults` fills each key on its own. `ApplyReviewerDefaults`
  fills the three tool lists only when none is given.
- A claude researcher takes the builder's model only when the builder is claude.
- A codex researcher defaults to `sandbox: read-only`, as `docs/RESEARCH.md`
  R2 says.
- `allowed_tools` holds both `Write(docs/research/**)` and
  `Edit(docs/research/**)`. Claude Code's permission documentation says a file
  write is matched against `Edit` rules and a path on `Write` is ignored, so
  the `Edit` rule is the one that works.

## Consequences

- Setting one tool list does not hand Bash to an agent that reads untrusted
  pages. A user who does want Bash has to set all three lists.
- The researcher and the reviewer treat a partly set tool list differently.
- A codex researcher cannot write its document; Kalfa has to write it from the
  final message, as R2 plans.
- Code that switches on a provider must handle `command` before it handles
  `agents.artist`: today "not claude" means codex almost everywhere.
- `kalfa doctor` and `kalfa validate` do not mention the two agents yet.

## Alternatives considered

- **Adding `command` to `Providers`**: every role would accept it, and its
  error message is pinned by a parity golden.
- **The reviewer's all-or-nothing rule**: a researcher with only
  `disallowed_tools` set would have Bash among its tools.
- **`capabilities` as a pointer to a slice**: the same meaning with more
  ceremony than the other lists of `Agent`.
