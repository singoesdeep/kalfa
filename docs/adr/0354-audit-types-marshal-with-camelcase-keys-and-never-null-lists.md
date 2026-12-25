# 0354. Audit types marshal with camelCase keys, and Detect never returns a nil list

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
The task asks for JSON tags on the types of `internal/audit` but does not name
the keys, nor say what an empty list looks like. Later tasks write these values
to reports and to `--json`.

## Decision
- Keys are camelCase, as in the rest of the repository (`packageManager`,
  `agentDocs`).
- `Detect` returns every list of `Project`, and the candidates, as an empty
  slice and not nil, so they marshal as `[]`.
- An unknown `line`, an empty `detail`, a root `dir` and an empty
  `packageManager` are left out.

## Consequences
- A reader of the JSON can iterate every list without checking for null, but
  must treat the four omitted fields as optional.
- Code that builds a `Project` without `Detect` has to keep to this itself: the
  types do not enforce it.

## Alternatives considered
- **Custom `MarshalJSON` methods.** They would enforce it everywhere, at the
  cost of code for a value that only `Detect` builds.
- **`omitempty` on the lists.** An absent list reads as not looked for.
