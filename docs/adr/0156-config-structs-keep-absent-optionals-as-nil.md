# 0156. Config structs keep absent optionals as nil pointers and nil slices, integers as `int`, and expose one `Parse` per sub-schema

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
`ConfigSchema.parse` returns a plain object in which an absent optional
field is missing, an empty list is `[]`, and a nullable default is `null`.
TypeScript code tests for these differences: `reviewer.allowed_tools`
undefined versus `[]`, `isolation.gc` absent versus `{auto: false}`, and
`max_run_cost_usd` unset versus set. `--json` output and the later parity
tests marshal the parsed config and compare it with `JSON.stringify`. Go
structs have no "absent", and the task left the Go data model open.
`z.number().int()` fields are JavaScript numbers. Other packages are also
going to need `AgentSchema.parse` and the other sub-schemas, because the
TypeScript tests and code call them directly.

## Decision
- Each schema is a struct whose json tags follow the schema's key order, so
  `json.Marshal` writes the keys in the order zod builds them.
- An optional scalar is a pointer with `omitempty`, for example `Model
  *string` and `MaxRunCostUsd *float64`. An optional list is a slice tagged
  `omitzero`: nil means absent and is omitted, and an empty non-nil slice
  means `[]` and is written. A defaulted list is never nil. A nullable
  field with a `null` default (`isolation.dir`, `autopilot.max_cost_usd`) is
  a pointer without `omitempty`, so nil is written as `null`.
- `.int()` fields are `int`. Every other number is `float64`. Validation
  runs on the float64, so a value that fails `int()` gives zod's issues,
  and the superRefine still sees `policy.parallel` as zod does (`1.5`,
  `Infinity`).
- `pricing` is `map[string]Price`.
- `Parse(raw any) (Config, []validation.Issue)` returns a zero `Config`
  whenever there are issues, as `safeParse` returns no data. `ParseAgent`,
  `ParseGate`, `ParsePolicy`, `ParseObservability`, `ParseNotify`,
  `ParseIsolation`, `ParsePrice` and `ParseAutopilot` are the sub-schemas'
  `safeParse`. `ApplyReviewerDefaults` is exported as the pre-parse
  transform.
- Exported defaults (`DefaultDenyCommands`, `DefaultProtectedPaths`, and so
  on) are package variables. `Parse` copies them into each config, so
  changing a parsed config never changes the defaults.

## Consequences
Marshalling a parsed config reproduces `JSON.stringify(ConfigSchema.parse(x))`
byte for byte. `testdata/schema.json` pins this for every default and for a
fully set config. This only holds with a `json.Encoder` that has
`SetEscapeHTML(false)`. Plain `json.Marshal` writes `<`, `>` and `&` as
`<`, `>` and `&`, and `JSON.stringify` does not, so
`--json` and the parity code must encode the same way the test does. Callers must nil-check optional fields, and must use
`x == nil`, not `len(x) == 0`, to tell an absent list from an empty one.
`omitzero` needs Go 1.24 or later, and go.mod already requires 1.25.

There are some downsides:

- A Go map marshals its keys sorted, but `JSON.stringify` keeps insertion
  order. A config with several `pricing` rows therefore serialises in a
  different key order, which is the same limitation ADR 0154 describes for
  unknown keys. Parity tests comparing `pricing` must compare it as an
  object, not as text.
- An `.int()` value beyond the int64 range, which JavaScript accepts as an
  integer, cannot be held in Go. No real setting comes near that range.
- The exported default slices can be changed by a careless caller. Making
  them functions would prevent that, but they would no longer read like the
  TypeScript constants.

## Alternatives considered
- **`map[string]any` as the parsed config.** This would keep insertion order
  and absence, but every caller would lose types and need casts. The port
  is meant to be typed Go.
- **An `Optional[T]` generic wrapper.** It reads worse than a pointer at
  every use, and it needs custom JSON methods to get the same output.
- **`float64` for every number.** It is simpler to parse, but timeouts and
  counts would become floats in every package that uses them.
