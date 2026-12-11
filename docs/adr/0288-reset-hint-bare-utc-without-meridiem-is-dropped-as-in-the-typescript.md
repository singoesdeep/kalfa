# 0288. A reset hint's bare UTC/GMT after a time without am/pm is dropped, as in the TypeScript

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
Review finding 20261208-172111 T5. In `providerResetAt`
(`src/agents/provider-failure.ts`), the clock pattern is
`(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\b(?:\s*\(([^)]+)\)|\s+(UTC|GMT)\b)?`.
With no am/pm, `\s*` takes the space before `utc`. `\b` still holds there,
the bare-zone branch's `\s+` then has no space to match, and the optional
group matches empty. Because the overall match has already succeeded,
nothing backtracks. So `resets 7:30 utc` is read in the process's zone
(07:30 Los Angeles in the test, 15:30Z) instead of 07:30Z. `resets 5pm UTC`
is unaffected, because `pm` stops the `\s*` from reaching the zone.

The Go port reproduces this, and `reset_test.go` already pins it with
`{"resets 7:30 utc", "2026-12-06T15:30:00Z"}`. But it had neither the ADR
nor the `// TODO(port):` that `docs/GOPORT.md` asks for when a TypeScript
bug is ported.

## Decision
Port the behaviour as is. `clockHint` in `internal/agents/reset.go`
carries a `// TODO(port):` naming this record, and the test row has a
comment saying that the expectation is the quirk.

## Consequences
- The Go and TypeScript runners compute the same wait for the same
  message.
- A provider that prints `7:30 UTC` makes both runners wait for the wrong
  time: early or late by the local offset. The provider-wait backoff and
  its caps are unchanged.
- Fixing it means changing the TypeScript pattern (for example to
  `\s*(am|pm)?\b` followed by a branch that can take the space back) and
  this record's test row together.

## Alternatives considered
- **Fix it in Go only.** Rejected: the TypeScript is the specification for
  the port, and the two runners would then sleep for different times.
