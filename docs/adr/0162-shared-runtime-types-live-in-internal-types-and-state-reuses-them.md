# 0162. The shared runtime shapes of `src/types.ts` and `ProviderFailure` live in `internal/types`, and `internal/state` reuses them

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
G2 (processes, git, gates, agents, review) passes `AgentRun`, `GateResult`,
`ReviewResult` and friends between packages. In TypeScript they live in
`src/types.ts`, which is no single `src/<dir>`, so GOPORT.md's
one-package-per-directory rule gives them no home.

`AgentRun.providerFailure` is a `ProviderFailure`, declared in
`src/agents/provider-failure.ts`, and `provider-failure.ts` imports from
`types.ts` too. Go forbids that import cycle: if `ProviderFailure` lived in
`internal/agents`, `internal/types` would import `agents`, and `agents`
already needs `types`.

The parked G1 work (stash `f53694a7`, `internal/state/types.go`, never
landed) defines its own `GateResult` and `CostQuality` (with
`CostQualityOf(*CostQuality, *bool)`) next to the run record types. That
`GateResult` uses `float64` for `exitCode` and `durationMs`, `*string` for
optional strings, and carries an `Extra` map for keys the passthrough schema
keeps. `internal/state` does not exist on this branch.

## Decision
- New package `internal/types` holds `Feedback`, `CostQuality` (string
  constants `reported`, `estimated`, `unknown`) with `CostQualityOf`,
  `AgentRun`, `ToolEvent`, `GateResult`, `ReviewClaim`, `ClaimCheck`,
  `ReviewFinding`, `ReviewResult`, and `ProviderFailure {Kind, Message}`
  with the constants `ProviderFatal` and `ProviderTransient`.
  `ProviderFailure` is here, not in `internal/agents`, only to break the
  cycle; the patterns and the classifier stay in `agents` when it is ported.
- Fields and JSON keys follow the TypeScript interface order and names.
  Every optional field is a pointer with `omitempty` (`*bool`, `*int`,
  `*string`, `*CostQuality`, `*ClaimCheck`), so a present zero or empty
  value is written and an absent one is not, matching ADR 0156 and the
  stash. Required numbers that are costs or durations are `float64`, so any
  JSON number TypeScript wrote decodes; `exitCode`, `line` and `pid` are
  `int`, as process exit codes, line numbers and pids are always integers.
- `CostQualityOf(costQuality *CostQuality, costKnown *bool)` has the
  stash's signature; an empty quality counts as absent, like the
  TypeScript's truthiness test. `AgentRun` and `ReviewResult` also have a
  `Quality()` method.
- `ReviewResult` marshals its three finding lists as `[]` when nil.
- Not ported here: `TaskStatus`, `Phase`, `AttemptRecord`, `TaskRecord`,
  `RunRecord` and the replan types. They belong to `internal/state` (G1).
- **Reconciliation with the stash.** When `internal/state` is ported it must
  not redefine `GateResult` or `CostQuality`: it uses `types.GateResult`,
  `types.CostQuality` and `types.CostQualityOf` directly or as type aliases
  (`type CostQuality = types.CostQuality`). The stash's differences are
  resolved as follows: `exitCode` becomes `int` (a non-integer exit code
  would already be invalid); optional strings are pointers on both sides
  already. The passthrough `Extra` keys are state's concern, not a field of
  the shared shape: state keeps them in a wrapper it owns (for example a
  struct embedding `types.GateResult` plus `Extra`, with its own
  `MarshalJSON`) or rejects the alias and documents why in a record that
  supersedes this one.

## Consequences
- Every G2 package imports `internal/types` and nothing imports a package
  just to reach a shared shape. `agents` can import `types` freely.
- Callers write `ptr(...)` helpers for optional fields; reading them needs a
  nil check. That is the price of keeping absent and zero apart in a frozen
  file format.
- The stash's `state/types.go` cannot be applied as it is: its `GateResult`
  and `CostQuality` must be deleted and pointed here, and its `ExitCode`
  tests adjusted to `int`. Whoever lands G1 has to do that rewrite.
- Unknown keys in a `GateResult` read straight into `types.GateResult` are
  dropped; only state's wrapper can keep them.

## Alternatives considered
- **`ProviderFailure` in `internal/agents` and `AgentRun` there too.**
  Rejected: `gates` and `review` would import `agents` only for shapes, and
  `review` is itself imported by the runner next to `agents`.
- **Put the shapes in `internal/state` now.** Rejected: the task forbids
  creating `internal/state`, and G2 packages should not depend on the state
  store.
- **Plain strings with `omitempty` for optional strings.** Rejected: an
  explicitly empty string would be silently dropped, and it would diverge
  from ADR 0156 and the stash.
- **`float64` for `exitCode`** as the stash has it. Rejected for the shared
  shape: every producer writes an integer, and `int` is what `exec` returns.
