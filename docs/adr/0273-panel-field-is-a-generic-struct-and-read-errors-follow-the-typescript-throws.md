# 0273. The panel's `Field<T>` is a generic `Field[T]` struct, and data readers return errors where the TypeScript throws

- **Status:** accepted
- **Task:** T13
- **Reversal cost:** moderate

## Context
src/panel/data/field.ts types a file-backed field as `T | null | {problem}`
and builds it with `attempt(fn)`, which turns a throw into a problem. Go has
no union type, and the run readers (runs.ts) also let some failures escape as
exceptions — `readdirSync` on an unreadable runs directory — which the server
turns into a 500.

## Decision
`Field[T]` is `struct{ Value *T; Problem *Problem }`; the zero value is null,
and its `MarshalJSON` writes the value, `null` or `{"problem": ...}`.
`attempt` takes `func() (*T, error)`: a nil value is null, an error (or a
panic) is a problem with the error's text. Response bodies are structs whose
field order is the TypeScript's object order, with no `omitempty` on fields
the TypeScript always writes (nullable ones are pointers, written as `null`);
`TaskCounts` is a struct so the counts keep `pending, running, done, blocked,
skipped` order. Readers that throw in TypeScript (`listRunIds`, `listRuns`,
`runDetail`, `readArtifact`'s final read) return an `error`, which the route
returns, so the server answers 500 as it does for a thrown error; a 404 is an
`*HttpError`.

## Consequences
Later data routes (overview, plan, config, docs, queue, auto) reuse `Field`,
`attempt`, `optional` and `problemText`. The problem text is Go's error text
where Go's errors differ from Node's (`state.ReadStateFile`'s, per ADR 0188).
A `Field` must be built through its helpers; setting both fields is a bug the
type does not prevent.

## Alternatives considered
`any` holding the value, nil or a `Problem`: loses the type of the value and
makes every reader type-assert. An interface with three implementations:
more code for no extra safety.
