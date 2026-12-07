# 0088. Start a Codex stderr diagnostic at the line the winning pattern matches

- **Status:** superseded by 0098
- **Task:** F1.2
- **Reversal cost:** trivial

## Context
ADR 0074 classifies Codex JSONL error events and stderr together and uses the first matching diagnostic for both the reset hint and the stop reason. A JSONL event is one diagnostic, but stderr is a whole stream that can hold unrelated lines (`Reconnecting...`) before the real error. `ProviderWait` shows only the first line of the selected message, so with stderr `Reconnecting...\nInvalid API key` the run stopped correctly but reported `Reconnecting...`. Narrowing stderr to a single line would fix the display but drop a reset hint that Codex prints on the following line.

## Decision
This refines ADR 0074 without replacing its ordering. `codexProviderFailure` walks `PROVIDER_FAILURE_PATTERNS` in order, trying JSONL error events first and then stderr for each pattern. When stderr wins, the message starts at the first stderr line that the winning pattern matches and keeps every line after it. Lines before the match are dropped. If the pattern matches only across a line break, the whole stderr stream is kept, as before. JSONL event messages are used unchanged.

## Consequences
The stop reason and the `provider_wait` message both begin with the matching diagnostic, and a reset hint on a later line is still read by `providerResetAt`. A reset hint printed *before* the matching line is lost. Unrelated lines after the match still reach `providerResetAt`, which could in principle pick up a reset phrase from them. `codexProviderFailure` now repeats the pattern-ordering loop instead of calling `classifyProviderFailure`, so a change to that ordering must be made in both places.

## Alternatives considered
Splitting stderr into one candidate per line would show the right reason but separate `Usage limit reached.` from `Resets at …` on the next line, so the runner would back off instead of waiting for the reset. Cutting the message to just the matching line has the same problem. Searching for a separate reset line in the whole stream would mix in hints that belong to other diagnostics.
