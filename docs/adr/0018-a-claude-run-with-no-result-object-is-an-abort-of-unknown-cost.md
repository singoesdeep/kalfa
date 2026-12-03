# 0018. A claude run with no result object is an abort of unknown cost, keyed on subtype `unparseable`

- **Status:** accepted
- **Task:** R5
- **Reversal cost:** trivial

## Context
`parseClaudeResult` fell back to `{ subtype: 'unparseable', aborted: false, costUsd: 0 }`
when stdout held no parseable result object, and `AgentInvoker` then reported the run as
`ok` with a reported cost of $0. SPEC R5 says such a run is aborted and its cost unknown,
but leaves open how the invoker learns the cost is unknown (`ClaudeResult` has no cost
quality field) and which error wins when the CLI also exited non-zero.

## Decision
- `parseClaudeResult` still keeps the raw trimmed stdout as `text` and `costUsd: 0`, but
  sets `aborted: true` for subtype `unparseable`. `parseClaudeStream` falls through to it
  unchanged.
- `describeAbort('unparseable')` says the claude CLI ended without a result object, so the
  work cannot be taken as complete and its cost is unknown.
- `AgentInvoker.invokeClaude` derives `costKnown = parsed.subtype !== 'unparseable'` and
  reports `costQuality: costKnown ? 'reported' : 'unknown'`. No new field on `ClaudeResult`.
  `costUsd` stays 0 for an unknown run, as the codex path already does for `'unknown'`.
- Error precedence: timeout first; then, for an unparseable run that exited non-zero, the
  existing `claude exited N: <stderr>` message (stderr is the more useful diagnosis of a
  crash); otherwise `describeAbort(subtype)` for any abort.

## Consequences
Totals that include such a run show as a floor (`$x+`), via the existing `costKnown`
handling. The subtype string is now load-bearing for cost quality: a future change that
renames `unparseable` must change the invoker too. A pretty-printed (multi-line) non-stream
JSON result, which Kalfa never requests, would still parse in the fallback and is unaffected.

## Alternatives considered
- Adding `costKnown` to `ClaudeResult`: more explicit, but widens an exported type for one
  case the subtype already identifies.
- Always using `describeAbort` even on a non-zero exit: hides the CLI's stderr, which is
  the only clue to why it crashed.
