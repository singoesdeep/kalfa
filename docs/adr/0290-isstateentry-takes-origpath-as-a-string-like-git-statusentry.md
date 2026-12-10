# 0290. `IsStateEntry` takes `origPath` as a plain string, `""` meaning absent, as `git.StatusEntry` does

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
`state.IsStateEntry(path, origPath, stateDir)` took `origPath` as `*string`,
with `nil` for an entry that is not a rename or copy. The values it filters
are `git.StatusEntry` values, and that type stores the same field as
`OrigPath string`, with `""` meaning absent (`internal/git/status.go`). Both
callers, `doctor.RunDoctor` and `runner`'s workspace status filter, turned
`""` into `nil` before calling. Review finding 20261208-214933 T2 flagged the
mismatch. The TypeScript `isStateEntry` takes `{ path, origPath? }` and treats
`undefined` as absent, so a Go-only convention had to be chosen.

## Decision
`IsStateEntry(path, origPath, stateDir string)`: an empty `origPath` is
absent, and any other value must also lie inside the state directory. The two
callers pass `entry.OrigPath` directly. The existing tests were converted
one for one (`nil` became `""`, `ptr(x)` became `x`), with every assertion
kept.

## Consequences
- Callers filtering `git.StatusEntry` values need no conversion.
- An empty origin path cannot be told apart from an absent one. Git never
  reports an empty path for a rename or copy, so no real entry is affected.
  Under the TypeScript, `origPath: ""` would be checked and would fail the
  test, so a hand-built entry with an empty origin is the one input where the
  two differ.

## Alternatives considered
- **Keep `*string`:** this matches the TypeScript's optional field more
  literally, but every caller has to write the same three-line shim.
- **Take a `git.StatusEntry`:** this reads best at the call site, but it would
  make `internal/state` import `internal/git` for one function, while `git`
  stays a leaf the state package does not otherwise need.
