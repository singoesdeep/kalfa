# 0315. In a parallel run the builder prompt asks for targeted tests only, and a claude builder defaults to `strict_mcp_config: true`

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
HANDOFF H3c names two ways builders hurt a parallel run: they bypass the gates
by running the full test suite themselves (often in the background, outside
the gate slot of ADR 0312 and the machine-load admission of ADR 0314),
and they start the user's MCP servers, one set per lane. The task fixed the
policy — targeted tests when `policy.parallel` > 1, and the reviewer's
`strict_mcp_config` default for the builder — but left open where the prompt
text lives, whether retries get it, and how the default is applied.

## Decision
- `internal/prompts` gains `ParallelTestingSection(parallel)` and
  `WithParallelTesting(prompt, parallel)`. Above 1 the section
  `## Running tests in a parallel run` is appended to the end of the builder
  prompt: run only the tests of what you changed, do not run the full suite or
  start test runs in the background, Kalfa runs the full verification
  commands after you. At 1 or below the prompt is returned byte-for-byte
  unchanged. `TaskPrompt` and `RetryPrompt` keep their signatures, so the
  prompt parity goldens are untouched.
- The runner's `builderPrompt` applies `WithParallelTesting(prompt, r.parallel)` to both the
  first-attempt and the retry prompt: a retry is a fresh session that would
  otherwise fall back to running everything.
- `internal/config` gains `ApplyBuilderDefaults`, run on the raw builder
  object before parsing, like `ApplyReviewerDefaults`: for provider `claude`,
  a missing `strict_mcp_config` key becomes `true`. Any present value
  (`false`, or `true`) is kept. Codex builders and every other builder key are
  unchanged — the builder's tools are not narrowed.

## Consequences
- The parsed config of every claude builder now carries
  `"strict_mcp_config": true`; the config parity goldens under
  `testdata/parity/config` and `internal/config/testdata/schema.json` were
  updated deliberately for that. The Go config now differs from the frozen
  TypeScript's here.
- A user whose builder relied on an MCP server must add
  `strict_mcp_config: false`. A run that used to work can now fail for want of
  a tool; the README says how to get it back.
- The instruction is advice, not enforcement: a builder can still run the full
  suite. The gates remain the check. Lanes are not ported yet (`Run` refuses
  parallel > 1), so the runner path is exercised only at parallel 1 today; the
  lane host must keep setting `r.parallel` for the section to appear.

## Alternatives considered
- A `parallel` parameter on `TaskPrompt`/`RetryPrompt`: changes the parity
  function signatures and their argument goldens for no gain.
- Putting the instruction in the system prompt: the task asks for the task
  prompt, and the system prompt is shared with paths that are not builds.
- Defaulting `strict_mcp_config` in `ClaudeArgs` instead of the config: it
  would work (the field is a `*bool`, so absent and `false` stay distinct),
  but it would not mirror `ApplyReviewerDefaults`, and the parsed config that
  `kalfa validate` and the config goldens show would not carry the effective
  value.
