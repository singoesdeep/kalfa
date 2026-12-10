# 0278. `BuildArgv` reads its values in `jsstr.Parse`'s form, and the catalog's Go shape encodes like the TypeScript

- **Status:** accepted
- **Task:** T15
- **Reversal cost:** moderate

## Context
`buildArgv(commandId, values: unknown)` validates whatever `JSON.parse` returned for a jobs
request, using `typeof` checks and `Object.keys` order (the first unknown key names the error).
The task fixes the Go signature as `BuildArgv(commandID string, values any)`, but not the
concrete types inside `any`. ADR 0270 makes request bodies `*jsstr.Object`, `[]any`, `string`,
`json.Number`, `bool` or `nil`. The catalog's TypeScript fields are unions: an option's
`default` is a string, number or boolean, and a command's `dangerous` is `true` or `{unless}`.
`jobs.ts` serves the catalog as `JSON.stringify({commands, excluded})`.

## Decision
- `BuildArgv` and `IsDangerous` accept the ADR 0270 form:
  - A plain object is a `*jsstr.Object`, enumerated through `Keys()` in JavaScript order.
  - A `map[string]any` is also accepted, with its keys enumerated sorted, since a Go map has no
    insertion order.
  - Anything else that is not absent is "values must be an object".
  - A missing key, `nil` and `""` are absent.
- Numbers may be `json.Number`, `float64` or an integer type. A `json.Number` out of float64 range
  is ±Infinity, as `JSON.parse` reads it.
- A number is checked as a float64: whole means finite with no fraction. It is written with
  `validation.FormatNumber`, which is `String(n)`, so `1.250` becomes `1.25` and `-0` becomes `0`.
- Errors are `*panel.ArgvError{Code, Message}` with the TypeScript codes and messages unchanged.
- `CatalogOption.Default` is `any` (a string, `float64` or `bool`). `Min` and `Max` are
  `*float64`, so `min: 0` stays distinct from an absent bound. `CatalogCommand.Dangerous` is
  `*CommandDanger{Always, Unless}`, and its `MarshalJSON` writes `true` or `{"unless":…}`.
- Struct field order and `omitempty` are chosen so that `encoding/json` writes each entry with
  the keys `JSON.stringify` writes for the TypeScript literals:
  - commands: id, path, description, mutating, dangerous, acceptsInput, argument, options;
  - options: id, flag, kind, default, dangerous, min, max, fractional, conflicts, choices, help.

## Consequences
The jobs route can pass the parsed body straight through. Tests can write values as Go maps.
`NaN` and `Infinity`, which JSON cannot carry, can be tested as `float64`. An unknown-key error on
a `map[string]any` with several unknown keys names the alphabetically first one, which may differ
from a browser's insertion order. Only `*jsstr.Object` reproduces the TypeScript exactly here.
Adding a catalog field means placing it in the struct where the TypeScript literal puts it, or
the served JSON key order drifts.

## Alternatives considered
- Typed values (`map[string]Value` or a struct per command): the browser sends arbitrary JSON,
  and the type errors are part of the contract.
- `map[string]any` only: loses the key order that decides the unknown-option message.
- `any` for `Min` and `Max`: a nil-able pointer says the same thing with less checking.
