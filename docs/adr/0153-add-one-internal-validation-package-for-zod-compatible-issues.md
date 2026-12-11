# 0153. Add one `internal/validation` package that every Go schema uses to reproduce zod's issues

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
docs/GOPORT.md lays the Go code out as one package per `src/<dir>`. The
TypeScript code validates with zod, and its error output is user-visible:
`formatIssues` in `src/config/load.ts` prints it for `kalfa.yaml` and plans,
and `formatValidationErrors` in `src/plan/generate.ts` prints it for planner
repairs and queue files. The plan, config and state schemas all have to
reproduce zod v3's default messages ("Required", "Expected string, received
number", "Unrecognized key(s) in object: 'x'", ...), its paths and its issue
order. There is no `src/validation` directory to mirror, and the port bans a
schema library, so each package would otherwise copy the same helpers.

## Decision
Add `internal/validation`, the one package beyond the one-per-`src`-dir
layout. It holds:

- `Issue{Path []string; Message string}`, with array indices as decimal
  path segments (`Index`, `Join`).
- `FormatIssues(issues, path)` and `FormatValidationErrors(issues)`, ports
  of the two TypeScript formatters, `(root)` for an empty path.
- Constructors for zod 3.25.76's default messages (`Required`,
  `InvalidType`, `InvalidLiteral`, `InvalidEnum`, `UnrecognizedKeys`,
  `NumberTooSmall`, `NumberTooBig`, `NotInteger`, `StringTooShort`,
  `ArrayTooShort`, `Custom`), each checked against zod in `node_modules`.
- `Kind(v)`, mapping decoded JSON/YAML values to zod's `received` names
  (integers from yaml.v3 and `json.Number` are `number`, NaN is `nan`).
- `Status` (`Valid`, `Dirty`, `Aborted`): zod skips a refinement when a
  fatal issue (`invalid_type`, `invalid_literal`, `invalid_enum_value`)
  aborted the value, but runs it when the issues only made it dirty
  (`too_small`, `too_big`, regex, unrecognized keys, custom, and
  `z.number().int()`'s "Expected integer, received float", which reads like
  a type error but does not abort; probed with zod 3.25.76). Hand-written parsers return a
  `Status` with each value and merge them upward, as zod's ParseStatus does.
- JavaScript-compatible helpers: `StringLength` (UTF-16 units, what zod's
  string min counts), `FormatNumber` (`String(n)`, e.g. `1e-7`, `1e+21`) and
  `ObjectKeys` (see ADR 0154).

Each schema stays hand-written in its own package (`internal/plan`,
`internal/config`, `internal/state`) and walks the decoded value itself,
in schema declaration order, reporting every issue.

## Consequences
One place owns zod's wording, so a message is fixed once and every schema
agrees. The cost is a package with no TypeScript twin, which a reader
looking for "the port of `src/x`" will not expect; its doc comment says why
it exists. Every later schema must use these constructors instead of
writing message text inline, and must thread `Status` correctly, or its
refinements will run (or not run) where zod's would not. zod messages this
package does not yet construct (string max, `.url()`, unions) are added here
when a schema needs them, checked against zod the same way.

## Alternatives considered
- **Copy the helpers into each package.** Three copies of the same message
  text drift apart, and the formatters are shared by plan, config and queue
  code anyway.
- **Put them in `internal/config`**, where `formatIssues` lives in the
  TypeScript. `internal/plan` and `internal/state` would then import the
  config package only for error text, and config itself imports plan
  (`loadPlan`), which makes a cycle.
- **A schema library.** Forbidden by docs/GOPORT.md, and none reproduces
  zod's messages anyway.
