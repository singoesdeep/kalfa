# 0270. Request bodies parse to `jsstr.Parse`'s form, and `bad_json` carries encoding/json's error text

- **Status:** accepted
- **Task:** T12
- **Reversal cost:** moderate

## Context
`server.ts` parses a POST body with `JSON.parse` and, when that throws, answers 400 `bad_json`
with `request body is not valid JSON: ` followed by V8's message, e.g.
`Unexpected end of JSON input`. Go has no V8, and the task fixes the prefix but not the suffix.
The handler also gets the parsed value as `Request.Body any`. Its Go shape was not fixed, and
every later POST route (jobs, queue, plan edits) will read it. `encoding/json` into `any` gives
`map[string]any` (key order lost) and `float64`. `internal/jsstr.Parse` gives `*jsstr.Object`
(key order kept, duplicate keys and `__proto__` as JavaScript keeps them) and `json.Number`, but
its error is the fixed string `jsstr: invalid JSON`.

## Decision
A non-empty body is first checked with `json.Valid`, which accepts what `JSON.parse` accepts,
including numbers outside float64's range (read as ±Infinity, written back as `null`). If it is
not valid, the answer is 400 `bad_json` with `request body is not valid JSON: ` plus the
`Error()` text of `json.Unmarshal` on the same bytes, e.g. `unexpected end of JSON input`.
`json.Unmarshal` is not used as the validity check, because it rejects `1e999`. If the body is
valid, it is parsed with `jsstr.Parse`, and that
value is `Request.Body`: `*jsstr.Object`, `[]any`, `string`, `json.Number`, `bool` or `nil`. An empty
body is `nil`, as the TypeScript's `undefined`. `route.go` documents the shape.

## Consequences
Echoing a body through `JSON(...)` reproduces `JSON.stringify(JSON.parse(body))` exactly, key
order included, and numbers stay exact until a route converts them. Route handlers must read
objects through `(*jsstr.Object).Get` and numbers through `json.Number`, not `map[string]any`
type switches, which is less idiomatic Go. A body is scanned twice: once to validate it, and
once more for either the value or the error text. Bodies are capped at 1 MiB, so the cost is
small. The
`bad_json` message after the prefix differs from the TypeScript for every input. Clients and tests
must match only the prefix and the code.

## Alternatives considered
`encoding/json` into `any` for the value: one parse, but key order and number exactness lost, and
a body echoed back would not match the TypeScript's. Translating Go's errors into V8's messages:
an open-ended mapping that would still drift between V8 versions. Returning `jsstr: invalid JSON`
as the suffix: says nothing about where the body is wrong.
