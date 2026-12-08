# 0196. `Describe` panics where the TypeScript `describe` throws, with V8's message

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
`describe(event)` in `src/cli/watch.ts` reads several fields with a type
assertion and no check. With a mistyped field it throws a `TypeError`
(each checked by running the function under tsx):

- `gates_done`: `results` is neither null nor an array
  (`results.filter is not a function`), or one of its elements is `null`
  (`Cannot read properties of null (reading 'ok')`).
- `task_landed`: `over` has a `length` above 0 but is not an array, such as a
  non-empty string or `{"length": 2}` (`over.join is not a function`).
- `landing_conflict` and `landing_reverted`: `with` is neither null nor an
  array (`(event.with ?? []).join is not a function`).

The task fixes the Go signature as `Describe(map[string]any) (string, bool)`,
which has no error result. GOPORT.md says a TypeScript bug is ported as is,
with an ADR and a `// TODO(port):` comment. ADR 0177 is the precedent for a
throw: `ToolEventsFromLine` panics with the TypeScript's message.

## Decision
`Describe` panics with `"TypeError: " + <V8's message>` in exactly those
cases, and each panic site carries a `// TODO(port):` comment naming this
record. Every other mistyped value is read with JavaScript semantics and
gives the TypeScript's line, including `.length` of a string (UTF-16 units),
of an object (its `length` key) and of a number (`undefined`).
`TestDescribePanicsWhereTypeScriptThrows` pins each panic with `recover`.

## Consequences
- A Go `watch` that describes a hand-edited or corrupt journal line crashes
  where the TypeScript `watch` crashes. Kalfa itself always writes arrays for
  these fields, so no real run is known to hit it.
- The panic messages are V8's for the code as it compiles today. They are
  not part of any golden, and a TypeScript refactor that changes them does
  not have to be mirrored.
- The fix, if wanted, is to treat a non-array as empty in both
  implementations and flip the test.

## Alternatives considered
- **Return false for a line that would throw.** It keeps `watch` alive, but
  it silently diverges from the specification, which the porting rules
  forbid.
- **Treat a non-array as empty.** The same divergence, and it invents output
  the TypeScript never prints.
