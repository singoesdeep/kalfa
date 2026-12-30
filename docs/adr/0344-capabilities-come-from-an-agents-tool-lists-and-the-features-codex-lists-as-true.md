# 0344. Capabilities come from an agent's tool lists and the features codex lists as true

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context

B2 says what each capability depends on, not how to read it. A claude tool list
may hold rules for part of a tool, and patterns. `codex features list` was
checked with codex-cli 0.172.0; its output is in
`internal/capability/testdata`. A line is a name, a stage of one or two words
(`stable`, `under development`, `removed`), and true or false. What the stage
should count for was open.

## Decision

- A `--version` answer counts only when it contains a version number.
- A codex feature is on when its line starts with its exact name and ends in
  `true`. The stage is ignored, so `removed ... true` counts as on. Output with
  no such line, true or false, is unreadable, and nothing is on.
- `--image` counts only as a flag at the start of a help line, not in prose.
- Claude tool names match exactly. `default` in `tools` is every tool. In
  `disallowed_tools` the name may be a pattern (`*`), and `Tool(*)` is the whole
  tool; a rule for some uses, such as `WebFetch(domain:example.com)`, leaves
  the tool available.
- `ImageFlag` and `CLIImageGen` are facts about the CLI. Neither the sandbox
  nor `capabilities` changes them.

## Consequences

- Routing can ask `CLIImageGen` about the reviewer's vendor although the
  reviewer itself is read-only.
- `allowed_tools`, `permission_mode` and `policy.deny_commands` are not read. A
  claude agent under `dontAsk` with `WebFetch` in `tools` only is shown with
  `web` and is refused when it uses it. The guide says so.
- A codex release that changes the format makes its capabilities not available
  until the table in `capability.go` is updated.

## Alternatives considered

- **Require the stage `stable`**: an enabled feature works at any stage, and
  the stage words are the likeliest part of the output to change.
- **Treat any rule that names a tool as denying it**: denying `Read(.env)`
  would make an agent blind to images.
- **Work out what `dontAsk` would refuse**: a second copy of Claude Code's
  permission rules, which change.
