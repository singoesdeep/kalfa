# 0195. `Journal` methods return their write errors, field values go through `encoding/json`, and events are decoded as plain maps

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
The TypeScript `Journal` (src/journal/journal.ts) throws when a write fails. It takes
fields as a JavaScript object, so any JSON-able value is allowed, `undefined` is left
out, and key order is insertion order. It hands `JSON.parse(line)` to `onEvent` and
returns those values from `read()`. The Go API in the task fixes `Event` to return
`error`, and sets `Read() []map[string]any` and `onEvent func(map[string]any)`. It
leaves open what `RecordBlocked` and `AppendBlocked` return, how arbitrary Go values
are written, and what to do with a line that is valid JSON but not an object.

## Decision
- `Event`, `RecordBlocked` and `AppendBlocked` return the error from
  `EnsureStateDir`, `CheckedTreePath` or the append, the same way `StateStore` does
  (ADR 0190). `New` returns the `EnsureStateDir` error.
- A `Field.Value` is converted with `jsstr.FromGo`, which goes through
  `encoding/json` and then the ordered parser:
  - struct fields are written in declaration order
  - Go maps are written with sorted keys
  - `json.RawMessage` and `*jsstr.Object` keep their own order
  - a nil value is written as `null`, because Go has no `undefined`
  - a top-level non-finite `float64` is written as `null`

  A value `encoding/json` rejects (a channel, or a nested NaN) makes `Event` return
  that error and write nothing.
- `onEvent` and `Read` decode lines with `encoding/json` into `map[string]any`, so
  numbers are `float64` and key order is lost. `Read` skips blank lines, lines that do
  not parse, and lines that are not objects. If the file is missing or cannot be read,
  `Read` returns an empty, non-nil slice.
- Appends to the journal file are serialised with a mutex, so lines from concurrent
  goroutines in one process do not interleave.
  - *Amended in T4:* `AppendBlocked` (and so `RecordBlocked`) now takes the same
    mutex around its BLOCKED.md existence check and append. Without it, two
    goroutines blocking tasks on a tree with no BLOCKED.md could both write the
    `# Blocked` heading.

## Consequences
- Callers that need key order inside a field value must pass a struct,
  `json.RawMessage` or `*jsstr.Object`, not a `map`.
- Consumers of `Read` and `onEvent` cannot see the key order on disk. If a later port
  needs it (for example to re-serialise an event byte for byte), it has to read the
  file with `jsstr.Parse` itself.
- A journal line that is not an object, such as `5`, is invisible to `Read`, where the
  TypeScript would return it. Kalfa never writes such a line.
- If the journal file exists but cannot be read (permissions, or it is a directory),
  `Read` returns no events. The TypeScript would throw. `kalfa report` then shows an
  empty run instead of an error.
- `onEvent` is skipped for a written line that does not decode into a map. In practice
  that does not happen: the fallback and the envelope always produce an object, and a
  whole-line redaction that parses as a non-object needs a pattern built to do it.
- A failed append to `BLOCKED.md` is now an error the caller has to handle. In the
  TypeScript it was an exception that would end the run.

## Alternatives considered
- **Panic on a write error, as the TypeScript throws.** That is unidiomatic, and the
  state store has already chosen error returns.
- **Return `[]any` from `Read` to keep non-object lines.** The task fixed the type,
  and every consumer reads events as objects.
- **Reject Go maps as field values.** That is safe for ordering, but too strict for
  the common case where order does not matter.
