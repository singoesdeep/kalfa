# 0205. `ExtractJSON` decodes with `encoding/json` into plain values, and reports "none" with a boolean

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
`extractJson` returns whatever `JSON.parse` produced, or `undefined`. Go has
no `undefined`, and the port has two decoded forms to choose from:
`encoding/json` into `any` (`map[string]any`, `float64`), or `jsstr.Parse`
(`*jsstr.Object`, `json.Number`), which keeps key order. The result of
`ExtractJSON` goes straight into a schema parser. In this task that is
`ParseRevisionPayload`. In G4 it will be `plan.ParsePlan` and the interview's
question payload. Those parsers, through `validation.AsObject` and
`validation.Kind`, only recognise plain maps. `validation.Kind` names a
`*jsstr.Object` "unknown".

## Decision
- `ExtractJSON(text) (value any, ok bool)` returns `ok == false` where the
  TypeScript returns `undefined`. A reply that parses to JSON `null` is
  `(nil, true)`.
- Each candidate is decoded with `json.Unmarshal` into `any`. The candidates
  are the trimmed text, the first fenced block and the outermost braces, tried
  in the TypeScript's order. Trimming uses `jsstr.Trim`.
- The fence regexp is the TypeScript's, compiled by RE2. RE2's `\s` is ASCII
  only, so it can stop short of some Unicode white space that JavaScript's
  `\s` would consume. That white space is then at the start of the captured
  group, and it is trimmed with JavaScript's `trim` before parsing, so the
  candidate is the same.

## Consequences
- The value can be passed to every hand-written schema parser in the port
  without conversion.
- Unknown keys are reported in `validation.ObjectKeys` order (ADR 0154), not
  in the order the reply listed them. This only matters for the text of an
  `Unrecognized key(s)` message when there are several unknown keys.
- `encoding/json` rejects a number literal outside float64's range (`1e999`),
  which `JSON.parse` reads as `Infinity`. A reply containing one is "no
  parseable JSON" in Go but a schema error in the TypeScript. Both are
  repaired by asking again, but the repair text differs.

## Alternatives considered
- **`jsstr.Parse` (ordered objects).** It would match JavaScript's key order
  exactly. But every caller would first have to convert to plain maps
  (`internal/plan` has an unexported `plainValue` for this) and would lose the
  order again in doing so.
- **Return `nil` for "none".** That would make a reply of `null` look the same
  as no JSON at all. The TypeScript tells the two apart (`null` goes on to a
  schema error, `undefined` to "no parseable JSON").
