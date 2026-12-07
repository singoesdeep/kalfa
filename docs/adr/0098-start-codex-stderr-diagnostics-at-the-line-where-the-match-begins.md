# 0098. Start a Codex stderr diagnostic at the line where the winning pattern's match begins

- **Status:** superseded by 0105
- **Task:** F2.2
- **Reversal cost:** trivial

## Context
ADR 0088 starts a Codex stderr diagnostic at the first *line* the winning pattern matches, and keeps the whole stream when the pattern matches only across a line break. Several patterns use `\s`, which also matches a newline. The `api-status` pattern matches `HTTP error\n503`, for example. So with stderr `Reconnecting...\nHTTP error\n503`, the pattern matches the stream, no single line matches, the whole stream is kept, and `firstLine` reports `Reconnecting...` as the stop reason (review finding 20261206-153903:F1.2:1).

## Decision
This supersedes ADR 0088. Its ordering stays the same: for each pattern, JSONL error events come first, then stderr. `fromMatchingLine` in `src/agents/provider-failure.ts` runs the winning pattern once on the full stderr (`pattern.exec`). It finds the start of the line that holds `match.index`, meaning the character after the last `\n` or `\r` before it. It returns stderr from there to the end, trimmed. When no earlier wrapped match exists, a match on one line gives the same result as before. A match that wraps onto later lines now starts at the line where the match begins and no longer falls back to the whole stream.

## Consequences
The stop reason and the `provider_wait` message begin with the line where the diagnostic starts (`HTTP error`), and reset hints on later lines still reach `providerResetAt`. For a wrapped match, only that first line is shown, not the status code on the next line. The kind (transient/fatal) still comes from the full match. The leftmost match in the stream wins. That can be an earlier wrapped match rather than a later single-line match of the same pattern, which is the earlier diagnostic and so the right one. The trade-offs ADR 0088 lists for a reset hint *before* the match, and for unrelated lines *after* it, still apply. Line endings in the kept suffix are now preserved instead of being normalised to `\n`. `firstLine` and `providerResetAt` accept every line-ending form, so this changes nothing they read.

## Alternatives considered
Joining the wrapped lines into a single line (`HTTP error 503`) would show more, but it rewrites provider output and makes reset-hint parsing depend on that rewrite. Keeping ADR 0088's whole-stream fallback is the reported bug. Adding the `m` flag or splitting per line would still miss matches that wrap across lines.
