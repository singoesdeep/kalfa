# 0177. `ToolEventsFromLine` panics on a line that is JSON `null`, as the TypeScript throws

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
`toolEventsFromLine` in `src/agents/provider.ts` guards `JSON.parse` with a
`try`, then reads `(parsed as ...)?.message` with optional chaining but
`(parsed as ...).type` without it. For a line whose JSON is `null`, the
second read throws `TypeError: Cannot read properties of null (reading
'type')` (checked with node). Every other primitive (`5`, `"x"`, `true`)
reads `undefined` and returns `[]`. The function is called from the
`onLine` handler of `runProcess`, outside any `try`, so the throw escapes the
stream's data handler. GOPORT.md says a TypeScript bug is ported as is, with
an ADR and a `// TODO(port):` comment.

## Decision
`ToolEventsFromLine` panics with the same message when the line parses to
JSON `null`, and carries a `// TODO(port):` comment naming this record. Every
other line behaves as the TypeScript does: unparseable lines and non-assistant
values return an empty, non-nil slice. A test pins the panic with `recover`.

## Consequences
- The Go invoker, when it is ported, inherits the crash on a `null` line
  unless it recovers. `claude --output-format stream-json` writes one object
  per line and never a bare `null`, so no real run is known to hit it.
- Fixing it later is a one-line change in both implementations, plus
  flipping the test to expect `[]`; it should be done in the TypeScript too,
  so the two stay in step.

## Alternatives considered
- **Return an empty slice.** The obvious fix, but it silently diverges from
  the specification, which the ground rules forbid without a pinning test.
- **Return an error.** Changes the signature for a case that never occurs,
  and still diverges from the TypeScript's behaviour.
