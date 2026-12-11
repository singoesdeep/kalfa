# 0194. `RedactEvent` takes the serialized line and works over an ordered JSON `jsstr.Object` exported from `internal/jsstr`

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
`redactEvent` in src/journal/journal.ts takes a JavaScript object. It serializes the
object with `JSON.stringify`, parses fragments back with `JSON.parse`, and builds
masked objects with `Object.defineProperty`. Its correctness depends on JavaScript
object semantics. Keys keep insertion order, except that integer-like keys come first.
A redefined key keeps its first position. A key named `__proto__` is an own property.
The coverage offsets it compares against (ADRs 0093, 0102 and 0109) are UTF-16 code
units over that exact serialization.

Go's `map[string]any` keeps no order, and `encoding/json` escapes HTML and formats
numbers differently. `internal/jsstr` already had an unexported ordered decoder
(`decodeOrdered`) and a writer behind `Stringify`. The task allowed the Go function to
take either the serialized string or an ordered value.

The JavaScript patterns in two required tests use lookahead (`privateKey(?=":123)`).
The Go `Redactor` skips those patterns (ADR 0187), so those tests need some other way
to run.

## Decision
- `internal/jsstr` exports its ordered value:
  - `Object` (`NewObject`, `Set` with `defineProperty` semantics, `Get`, `Keys` in
    V8 enumeration order, `Len`, and `MarshalJSON`).
  - `Parse`, which is `JSON.parse` into nil, bool, `json.Number`, string, `[]any` or
    `*Object`.
  - `Encode`, which is `JSON.stringify` of those values (plus `float64` and `int`).
    It panics on any other type.
  - `FromGo`, which turns any value `encoding/json` can marshal into `Parse`'s form.

  `Stringify` and `StringifyIndent` now use `Parse` and `Encode`, and their output
  is byte-identical to before.
- `RedactEvent(serialized string, redactor EventRedactor) string` takes the line
  exactly as `jsstr.Encode` wrote it. `Journal.Event` passes that line.
- `spanned`, `mask` and `redactJson` are ported line for line over `*jsstr.Object`.
  Every offset is counted with `jsstr.Len` of the written pieces, in UTF-16 units. The
  "everything" range is `[0, Len(serialized)+1)`. The `text === serialized` guard is
  kept, so input that is valid JSON but not in canonical form masks every value.
- There are cases with no TypeScript counterpart, because the TypeScript always
  serializes the event itself:
  - Input that is not JSON returns the whole-line redaction if that parses.
    Otherwise it returns `{"redacted":"event"}`.
  - In `redactJson`, a pair redacted into a parseable array contributes its indices,
    as `Object.entries` does. A pair redacted into another primitive contributes
    nothing. JavaScript would enumerate a string's code units and throw on `null`.
- `EventRedactor` is an interface with `Redact` and `RedactWithCoverage`, which
  return the `internal/state` result types. `Journal` stores its redactor as an
  `EventRedactor`, while `New` takes a `*state.Redactor`. The in-package tests swap in
  a test double for the two lookahead cases. The double matches the pattern together
  with its lookahead and replaces only the capture group.

## Consequences
- `internal/jsstr` has one ordered JSON value that `Stringify` and the journal share,
  tested in `internal/jsstr`. `internal/state` keeps its own ordered `Extra` for
  passthrough keys (ADR 0188). That type is narrower, and this record does not
  merge the two.
- Callers that already hold a Go value have to serialize it with `jsstr.Encode`
  before calling `RedactEvent`. If they hand over JSON in another form (different
  whitespace or number spelling), the fallback masks every value.
- The two lookahead cases test the masking logic, not the Go `Redactor`. A user who
  configures such a pattern still gets it skipped and reported by `kalfa validate`.
- `Encode` panics on an unconverted Go type, so callers must go through `FromGo`.
  That is a programming error, not a runtime condition.
  - *Amended in T4:* `FromGo` reaches `Encode` through `Object.MarshalJSON` when
    the value holds a `*jsstr.Object`, so an `Object` carrying an unconverted
    value (an `int64`, a struct, a `[]string`) panicked inside `Journal.Event`,
    whose contract is to return an error and write nothing.
    `Object.MarshalJSON` now checks the object first and returns that error.
    `Encode` itself still panics.

## Alternatives considered
- **Take an ordered value as input.** This saves one encode and parse, but it puts
  the burden of producing the canonical serialization on every caller.
- **A second ordered-JSON type inside `internal/journal`.** The task asks for reuse,
  and two implementations would drift apart on key order or number form.
- **Make the Go `Redactor` support lookahead.** That is out of scope and contradicts
  ADR 0187.
