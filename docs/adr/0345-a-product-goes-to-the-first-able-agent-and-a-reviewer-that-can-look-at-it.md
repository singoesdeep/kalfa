# 0345. A product goes to the first able agent, and to a reviewer that can look at it before one of another model

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** moderate

## Context

`docs/BEYOND-TESTS.md` B2 and the task fix the order of the producers and the
reviewers. They left open what "provider and model differ" compares, what
happens when the only agent that can see is the one that made the product, and
what the builder in a read-only form is: `config.ApplyReviewerDefaults` keeps
every key that is set, and a parsed builder has its write permissions set.

## Decision

`capability.Pick` decides, from the config and what `Detect` found.

- Two agents are the same model when provider and model are both equal. An
  absent model is the CLI's default and equals only another absent one, as in
  `config.SameVendorWarning`.
- The reviewers considered are the configured one, then the read-only builder.
  For `asset` and `design` those without `see` are dropped first. Then the first
  of another model than the producer is taken, and failing that the first. So
  the builder may review its own design when the configured reviewer is blind;
  `kalfa validate` marks that as a weaker review.
- The read-only builder takes `permission_mode`, `strict_mcp_config` and the
  tool lists from `ApplyReviewerDefaults` on the provider alone. A tool the
  builder's `tools` lacks is left out, and its `disallowed_tools` are added. For
  codex it is `sandbox: read-only`. A claude builder without `Read` cannot review.
  Model, limits, `add_dirs` and `system_prompt_append` are kept.
- The reviewer's vendor counts by `CLIImageGen` narrowed by the reviewer's
  `capabilities`. Its copy always has `sandbox: workspace-write`.
- A task's producer and reviewer problems are both reported.

## Consequences

- The runner can use a `Choice` as it is, without reading the config again.
- A blind configured reviewer can mean a model judges its own design. It did
  look at it, in a fresh session, but it shares its own blind spots.
- A reviewer set to `danger-full-access` makes assets under `workspace-write`.
- A model named explicitly that is also the CLI's default counts as another one.
- The configured reviewer is used as configured. A codex reviewer defaults to
  `sandbox: workspace-write`; routing does not change that.

## Alternatives considered

- **Blocking a design whose configured reviewer is blind**: the task says a
  blind agent is not chosen while another candidate has `see`, and the builder
  is one.
- **Requiring provider and model to both differ**: a claude opus reviewer of a
  claude sonnet builder, a supported setup, would not count as another model.
- **Passing the whole parsed builder to `ApplyReviewerDefaults`**: it would keep
  `bypassPermissions` and every write tool.
