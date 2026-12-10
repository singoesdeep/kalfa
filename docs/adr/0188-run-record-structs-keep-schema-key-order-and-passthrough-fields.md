# 0188. Run record structs write keys in schema order, keep passed-through keys in an ordered `Extra`, and keep task insertion order

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
`.kalfa/runs/<id>/state.json` is a frozen file format (docs/GOPORT.md), and
`RunRecordSchema` in `src/state/schema.ts` is passthrough at every level, so a
field a newer Kalfa adds survives an older reader. The TypeScript writes
`JSON.stringify(record)`. A record it has read back is zod's output: the
shape's keys in declaration order, then the unknown keys in the input's own
property order (integer-like keys first, as JavaScript orders them).
Optional fields are absent or set, never `null`, and zod's `.optional()` and
`.default()` reject `null`. Several `GateResult` and `AttemptRecord` fields in
`src/types.ts` (`command`, `stdoutPath`, `truncated`, `stoppedBy`, …) are not
in the schema at all and only pass through, so they too come out in document
order. `Object.values(run.tasks)` order drives status output and cost sums,
and a Go map does not keep it. `json.Unmarshal` into structs would also lose
absent-versus-`null` and match keys case-insensitively.

This record was first written in parked stash `f53694a7` as 0160, a number
since taken by another record. Landing it had to reconcile it with ADR 0162,
which moved `GateResult` and `CostQuality` to `internal/types`.

## Decision
- **Types.** Each schema object is a struct whose json tags follow the
  **schema's** declaration order. Keys that are typed but not in the schema
  follow, in `types.ts` order. Following ADR 0156: optional scalars are
  pointers with `omitempty`, optional lists are slices with `omitzero` (nil
  is absent, empty is `[]`), `z.number()` fields are `float64`, and only
  `.int()` fields are `int`. Lists the TypeScript type requires (`attempts`,
  `gates`, `changes`, `landedOverReview.findings`) are written as `[]` when
  nil.
- **Shared shapes (ADR 0162).** State declares no `CostQuality`,
  `CostQualityOf` or `GateResult` of its own. `state.CostQuality` is an alias
  of `types.CostQuality`. A gate in an attempt is a `GateRecord`: it embeds
  `types.GateResult` and adds `Extra`, with its own `MarshalJSON`.
  `exitCode` is therefore an `int`. zod accepts any number there, but this
  parser reports a fraction as zod's `.int()` issue ("Expected integer,
  received float") instead of truncating it. No producer writes one.
- **Passed-through keys.** Every passthrough object has an `Extra`. It holds
  the order of all its passed-through keys as the document had them,
  including those that went into a typed field, plus the value of each
  untyped one as JSON text normalised by `jsstr.Stringify`. A non-schema key
  with the type the TypeScript writes goes into its typed field. One with
  another type stays in `Extra`, so it still round-trips. A `__proto__` key
  is dropped, as zod drops it, in objects and in `tasks` alike. `Extra` has
  `Keys`, `Get`, `Raw`, `Set` and `Delete`; `Set` appends a new key.
- **Writing.** `MarshalJSON` writes:
  1. the schema keys present, in struct order;
  2. the passed-through keys in `Extra`'s order, whether a typed field or
     `Extra` holds each one;
  3. any typed non-schema field `Extra` has never seen (one set by Go code).

  It then passes the text through `jsstr.Stringify`. That puts integer-like
  keys first, writes numbers in JavaScript's form, and leaves U+2028 and
  U+2029 raw. `RunRecord.Stringify()` is `JSON.stringify(record)`. Go's own
  encoder, wrapped around a `MarshalJSON`, escapes U+2028, U+2029 and
  (unless told not to) `<`, `>`, `&`. The writer of the file must use
  `Stringify`.
- **Decoding.** The document is decoded by hand into an order-keeping tree.
  Objects keep their keys in JavaScript order and each value's text; numbers
  are `float64`, and one beyond the range is ±Inf as in `JSON.parse`. A
  repeated key keeps its first place and its last value. `ParseState` takes
  any Go value: it encodes it and decodes it again, so a Go map's keys come
  in Go's sorted order.
- **Tasks.** `RunRecord.Tasks` is an ordered `Tasks` type (`Get`, `Set`,
  `Delete`, `Len`, `Keys`, `Values`). It keeps JavaScript's own-property
  order: integer-like ids ascending, then insertion order, which for a file
  is the file's order. `Values()` is `Object.values(record.tasks)`.
- **Validation** is hand-written over the decoded tree and reproduces zod's
  issues, in zod's order, with `internal/validation`'s constructors. The
  error text is `<path> is not valid run state:` followed by
  `validation.FormatIssueLines`, the line formatter `validation.FormatIssues`
  now shares. `validation.FormatIssues` keeps its own `is not valid:`
  header.
- **`ReadStateFile`.** Any failure to stat the path means no state (`nil,
  nil`), as `existsSync` does. A read or parse failure is `unreadable`, with
  the message `<path> is not valid JSON: ` followed by Go's error text. That
  text is exempt from byte parity on the same terms as ADR 0158.

## Consequences
- A record read and written back reproduces what the TypeScript writes after
  its own read, byte for byte once minified. The four
  `testdata/parity/state` files check this against `loaded.record`. Unknown
  fields survive both readers.
- A record Go creates fresh is written in schema order, not in the
  TypeScript's object-literal insertion order. A first write by Go can
  therefore differ in key order from a first write by TypeScript. Parity
  tests of freshly created state must compare JSON values, not text.
- Callers must nil-check optional fields, go through `Tasks` methods instead
  of indexing a map, and read unknown keys through `Extra` methods.
- Every `MarshalJSON` re-normalises its subtree, so writing a record costs
  roughly its nesting depth in passes. State files are small.
- Attempt numbers, durations and finding counts are `float64` because the
  schema accepts any number there. Code that uses them as counts converts.
- A state file with a fractional `exitCode` loads in TypeScript and is
  refused here as `invalid`.
- A number past `float64` range decodes as ±Inf, which `MarshalJSON` cannot
  write: Go fails where JSON.stringify writes `null`. No producer writes one.
- A lone surrogate escape in a string becomes U+FFFD, as in `jsstr` (ADR
  0161).

## Alternatives considered
- **Sort unknown keys (`validation.ObjectKeys`, ADR 0154), as the stash
  did.** This is simpler, and enough for a value-level round trip. It cannot
  reproduce zod's output text, which the parity goldens pin, and it moves the
  typed passthrough keys of a gate.
- **`map[string]any` as the record:** keeps every key in order, but every
  caller in the runner, board and panel would lose types.
- **Put `Extra` on `types.GateResult`:** the stash's design. ADR 0162 rules
  it out, because passthrough is state's concern, not the shared shape's.
- **`float64` `exitCode` in a state-only gate struct:** accepts what zod
  accepts. It means a second `GateResult`, which ADR 0162 forbids.
- **Writing keys in the fresh-record insertion order:** matches the first
  write of a run but not any write after a resume. It also depends on the
  order of `setRunMeta` calls, which is not a static property.
