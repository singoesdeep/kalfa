# 0174. `ClaudeArgs` encodes `--json-schema` with a non-HTML-escaping `json.Encoder` and panics when the schema cannot be encoded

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
- The value is encoded with `json.NewEncoder` and `SetEscapeHTML(false)`. The
  trailing newline is removed. A `json.RawMessage` is compacted with its key
  order and string escapes unchanged. That is how callers pass a schema whose
  key order must match the TypeScript, such as `REVIEW_OUTPUT_SCHEMA`. Any
  other value is marshalled the usual Go way. This keeps ADR 0170's promise
  that a `json.RawMessage` in `InvokeOptions.OutputSchema` is passed through
  without re-marshalling. Compacting it only performs the minification that
  `JSON.stringify` always does.
- If encoding fails, `ClaudeArgs` panics with
  `agents: cannot encode --json-schema: <err>`. This matches the throw from
  `JSON.stringify`.

## Consequences
- A schema passed as a `json.RawMessage` produces exactly the
  `JSON.stringify` bytes. The tests check this against the pinned minified
  `REVIEW_OUTPUT_SCHEMA`.
- A schema passed as a Go map gets sorted keys. A schema passed as a struct
  gets its field order. Strings encoded by Go have U+2028 and U+2029 escaped as
  ` ` and ` `, and invalid UTF-8 becomes U+FFFD. The parsed JSON is
  still the same document, so the claude CLI reads the same schema. Only the
  argv bytes differ from the TypeScript's. Later ports that need byte parity
  must pass a `json.RawMessage`.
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
