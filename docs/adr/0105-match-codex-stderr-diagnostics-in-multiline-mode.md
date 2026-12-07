# 0105. Match Codex stderr diagnostics against the whole stream in multiline mode

- **Status:** accepted
- **Task:** F3.1
- **Reversal cost:** trivial

## Context
ADR 0098 runs the winning pattern once on the full Codex stderr so that a diagnostic wrapping across lines (`HTTP error\n503`) is found where it begins. The `api-status` pattern has a bare-status alternative anchored with `^` (`503 Service Unavailable`). Without the `m` flag that `^` only matches at the start of the whole stream. For stderr `Reconnecting...\n503 Service Unavailable\nRetry after 2 minutes\nHTTP error 503`, the bare status line was skipped. The match landed on the later `HTTP error 503`, and the retry hint above it was lost (review finding 20261207-055613:F2.2:1). ADR 0098 rejected the `m` flag, but only as a *replacement* for full-stream matching. It did not consider using the flag together with full-stream matching.

## Decision
This supersedes ADR 0098 and keeps its rules (pattern order, JSONL events before stderr, starting at the line where the match begins, keeping the suffix). `codexProviderFailure` in `src/agents/provider-failure.ts` builds `new RegExp(pattern.source, pattern.flags + 'm')` for each pattern. It uses that copy both to test stderr and to locate the match in `fromMatchingLine`. Matching still runs on the full stream, so wrapped matches are still found, and `^`/`$` now also match at line boundaries. The shared `PROVIDER_FAILURE_PATTERNS` and `classifyProviderFailure` (Claude) are unchanged.

## Consequences
A bare status line anywhere in Codex stderr now classifies the failure and wins when it comes first, and its retry hint reaches `providerResetAt`. Any future pattern that uses `^` or `$` gets line semantics on Codex stderr, though not on Claude messages or Codex JSONL events. Someone adding an anchored alternative needs to know about this difference. A new RegExp is compiled per pattern per Codex failure. That cost is negligible.

## Alternatives considered
Adding the `m` flag to the shared patterns would also change Claude classification and JSONL event matching, which is outside this finding. Matching line by line (ADR 0088) misses wrapped matches, the bug ADR 0098 fixed. Rewriting the alternative as `(?:^|\n)` would leave the same trap for every other anchored pattern.
