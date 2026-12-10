# 0174. `ClaudeArgs` encodes `--json-schema` as `JSON.stringify` does, with `jsstr.Marshal`, and panics when the schema cannot be encoded

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
`claudeArgs` in `src/agents/provider.ts` passes `JSON.stringify(extras.jsonSchema)`
as the `--json-schema` value. `jsonSchema` is `unknown`, and JavaScript keeps
an object's keys in insertion order. Go has no equivalent for an arbitrary
value: `encoding/json` sorts map keys, escapes `<`, `>` and `&` by default, and
always escapes U+2028 and U+2029 in strings it encodes itself. `JSON.stringify`
throws on a value it cannot encode (a cycle, a BigInt), so `claudeArgs`
throws, but the Go signature `ClaudeArgs(agent, extras) []string` has no error
result.

## Decision
- `ClaudeArgExtras.JSONSchema` is `any`. A nil interface is absent.
- The value is encoded with `jsstr.Marshal` (ADR 0286, which amends this
  record): minified, no HTML escaping, U+2028 and U+2029 raw, numbers in
  JavaScript's form. A `json.RawMessage` keeps its key order. That is how
  callers pass a schema whose key order must match the TypeScript, such as
  `REVIEW_OUTPUT_SCHEMA`. Its strings and numbers are re-written as
  `JSON.stringify` writes the parsed value, so an escape such as `\u003c` in
  the source comes out as `<`. Any other value is marshalled the usual Go
  way (struct fields in declaration order, map keys sorted) and then written
  the same way. This replaces the earlier encoding with a `json.Encoder` and
  `SetEscapeHTML(false)`, and the pass-through of a `json.RawMessage` that
  ADR 0170 describes.
- If encoding fails, `ClaudeArgs` panics with
  `agents: cannot encode --json-schema: <err>`. This matches the throw from
  `JSON.stringify`.

## Consequences
- A schema passed as a `json.RawMessage` produces exactly the
  `JSON.stringify` bytes. The tests check this against the pinned minified
  `REVIEW_OUTPUT_SCHEMA`.
- A schema passed as a Go map gets sorted keys. A schema passed as a struct
  gets its field order. Strings are written as `JSON.stringify` writes them,
  U+2028 and U+2029 included. (Before ADR 0286, `encoding/json` escaped them
  as `\u2028` and `\u2029`.) Invalid UTF-8 in a Go string becomes U+FFFD.
  The parsed JSON is the same document either way, so the claude CLI reads
  the same schema. Only key order can make the argv bytes differ from the
  TypeScript's. Later ports that need byte parity for an object whose key
  order is not sorted or declared must pass a `json.RawMessage`.
- A typed nil, such as `json.RawMessage(nil)`, is not absent. It encodes as
  `null`.
- An unencodable schema is a programming error and crashes the caller. No
  current caller can produce one.

## Alternatives considered
- **Make `JSONSchema` a `json.RawMessage` only.** This gives byte parity by
  construction, but it departs from the `unknown` parameter and from
  `InvokeOptions.OutputSchema any` (ADR 0170), which feeds this field.
- **Add an error result to `ClaudeArgs`.** This makes every caller handle a
  failure that the TypeScript treats as an exception, and the task fixes the
  signature as `[]string`.
- **Drop `--json-schema` when encoding fails.** That would silently remove
  the structured-output contract from a reviewer, which is worse than failing
  loudly.
