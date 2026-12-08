# 0199. Ledger passthrough keys are kept in a `*jsstr.Object`, and ledger integers past `Number.MAX_SAFE_INTEGER` are refused

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** moderate

## Context
`LedgerSchema` and `LedgerEntrySchema` are passthrough, because builders edit
`kalfa.findings.json` by hand and whatever they add must survive a rewrite. zod
writes the schema's keys first, in declaration order. It writes the unknown keys
after them, in the document's order, and JavaScript then moves integer-like keys
to the front. `internal/state` already has an ordered `Extra` type (ADR 0188),
but `internal/plan` must not import `internal/state` (ADR 0198). The other ordered
JSON value in the codebase is `jsstr.Object` (ADR 0194).

The ledger's `round`, `attempt` and `line` fields are `z.number().int()`. zod
accepts any integer-valued double, `1e300` included. A Go `int` cannot hold that
value, and no conversion would write it back the way `JSON.stringify` does.

## Decision
- `ReadLedger` decodes with `jsstr.Parse`, after a whole-document
  `json.Unmarshal` check that supplies the error text (ADR 0158). Validation
  runs over a plain `map[string]any` view, so type names in messages match zod.
  The unknown keys of the root and of each entry are copied, in document order,
  into an `Extra *jsstr.Object` (nil when there are none). Their values stay in
  `jsstr.Parse` form. `__proto__` is dropped, as zod drops it.
- `RenderLedger` builds a `jsstr.Object`: the known keys in schema order, then
  the `Extra` keys. It writes that object through `jsstr.StringifyIndent` with
  two spaces and adds a newline. Integer-like keys therefore come first, as in
  JavaScript. If an `Extra` key is the same as a known key, the typed field wins.
- Optional strings are `*string` (`file: ""` round-trips), optional integers are
  `*int`, and `landedOverReview` (literal `true`) is a `bool` where false means
  absent.
- An integer `round`, `attempt` or `line` beyond ±2^53−1 is reported with zod's
  `.safe()` messages: `Number must be less than or equal to 9007199254740991`
  and `Number must be greater than or equal to -9007199254740991`. The value is
  not truncated.
- The queue is strict, so it does not need this. `ReadQueue` decodes with
  `UseNumber` into maps, and its unrecognized keys follow ADR 0154.

## Consequences
- A ledger read and written back is byte-identical to what the TypeScript
  writes after its own read. The tests check this against `renderLedger`
  output, interleaved unknown keys included.
- G4 code that adds keys to `Extra` must pass values in `jsstr.Parse` form
  (`jsstr.FromGo`). `jsstr.Encode` panics on any other type when the ledger is
  rendered.
- There are now two passthrough representations, `state.Extra` and
  `*jsstr.Object`. They differ: state can keep a typed field in the passthrough
  order, but the ledger has no typed non-schema keys and does not need to.
- A ledger holding an integer past 2^53 loads in TypeScript and is refused in
  Go. Rounds, attempt numbers and line numbers never get that large.

## Alternatives considered
- **Copy `state.Extra` into `internal/plan`.** This duplicates code, and moving
  it to a shared package would touch `internal/state`, which is out of scope.
- **Sort the unknown keys (ADR 0154).** This is simpler, but every rewrite of a
  hand-edited ledger would reorder the builder's keys, and the file is
  committed.
- **Store `float64` for the integer fields.** This accepts what zod accepts, but
  it goes against the `.int()`-is-`int` convention of ADRs 0156 and 0188 and
  pushes conversions onto every G4 caller.
