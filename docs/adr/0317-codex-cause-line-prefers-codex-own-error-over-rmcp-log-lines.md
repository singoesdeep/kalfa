# 0317. A codex failure's cause line is codex's own last `ERROR` line, or its exit status, never an rmcp log line

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
docs/HANDOFF.md H3, "The outage's cause line": in the 2026-12-07 codex
outage every provider wait printed
`ERROR rmcp::transport::worker: ... (https://chatgpt.com/backend-api/ps/mcp)`.
`CodexProviderFailure` takes the first stderr line that matches a failure
pattern, and an rmcp transport error matches the network pattern
(`error sending request`). That line comes from the MCP client inside codex,
not from the call that failed. The task asks to prefer codex's own final error
(the last `ERROR` line not from rmcp, or the exit status) and to keep the full
stderr in the attempt's artifacts. It left open whether an rmcp line may still
decide the failure's kind, and what message the wait and the stop reason use.
No real recording of that stderr was kept.

## Decision
- `agents.CodexCause(failure, stderr, code)` runs on every codex provider
  failure in the invoker, after `CodexProviderFailure`. When the failure
  message's first line, the line a wait and the stop reason print, matches
  `\brmcp::`, the cause becomes the last stderr line that matches `\bERROR\b`
  and not `\brmcp::`, once ANSI colour codes are removed from the line.
  Neither pattern is anchored, so a timestamp prefix does not hide a line, and
  the cause line is reported without its colour codes. With no such line, the cause is
  `codex exited <code>` (`null` for a signal), as `CodexOutcome` words it.
- The new message is the cause line, a newline, then the original message.
  The first line changes, and the reset hints the original carried still
  count for the wait.
- The kind is kept: an rmcp transport failure still classifies the call as
  transient, so the provider wait still waits out an outage that shows only
  there. Only the reported cause changes.
- The full stderr already streams to `builder.stderr.log` (and to the
  reviewer's `.stderr.log`) in the attempt's artifacts. Nothing new is
  written. `internal/runner/artifacts_test.go` already covers it.
- The tests use stderr rebuilt from the line HANDOFF quotes, in codex's
  `tracing` format, in `testdata/fixtures/codex-stderr` (rmcp only, and rmcp
  around a `codex_exec` ERROR). It is not a recording.

## Consequences
- The wait line and `provider unavailable: codex: …` now name codex's error
  or its exit status. The rmcp line stays on the message's second line and in
  the stderr log.
- An rmcp-only failure reads `codex exited 1`, which says less than the rmcp
  line but does not blame the MCP endpoint for the call.
- If codex changes its log format so that its own errors are not `ERROR`
  lines, the fallback is the exit status. A real recording should replace the
  fixtures when one is captured.

## Alternatives considered
- Ignoring rmcp lines when classifying. The 2026-12-07 outage would then not
  have been recognised as a provider failure at all, and the task would have
  failed instead of waiting.
- Replacing the message with the cause line alone. The rmcp text and any
  reset hint after it would be lost from the stop reason.
