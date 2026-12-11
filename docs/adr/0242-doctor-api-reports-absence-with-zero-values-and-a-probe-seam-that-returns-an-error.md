# 0242. `internal/doctor` reports absence with booleans and zero values, and its probe seam returns an error

- **Status:** accepted
- **Task:** T15
- **Reversal cost:** moderate

## Context
`src/doctor/doctor.ts` uses `undefined` for "no head token", "not resolvable",
"no same-vendor warning", and for the optional fields of `Check`,
`ProbeResult` and `DoctorOptions`. The task fixed the shapes of `HeadToken`,
`ResolveExecutable`, `ProbeCli` and `SameVendorWarning`, but it left open the
struct fields and the `probe` seam that the next task's `RunDoctor` will
use. The seam is a function returning a Promise, which `safeProbe` expects
might reject. `kalfa doctor --json` prints the report with `JSON.stringify`,
so in a `Check` an absent `lines` (no key) and `lines: []` print differently.
`resolveExecutable` calls `statSync(..., { throwIfNoEntry: false })`, which
still throws on errors other than ENOENT, and `(string, bool)` cannot carry a
throw.

## Decision
- `HeadToken` and `ResolveExecutable` return `(string, bool)`, and
  `SameVendorWarning` returns `(detail, lines, ok)`. `false` stands for
  `undefined`.
- `ProbeResult{Found bool; Version, Error string}`: `""` means absent. Every
  consumer in the TypeScript tests these fields for truthiness, so an empty
  string and `undefined` already behave the same there.
- `Check.Detail` and `Check.Remedy` are strings, and `Remedy == ""` means
  absent: the renderer's `if (check.remedy)` treats them the same. `Check.Lines`
  is a slice where `nil` means absent and a non-nil empty slice means
  `lines: []`. `Check` has its own `MarshalJSON`/`UnmarshalJSON` that keep
  that distinction and the TypeScript key order
  (`id, label, status, detail, lines, remedy`). `DoctorReport` and `Counts`
  use plain tags in the TypeScript's order.
  `Check.MarshalJSON` does not HTML-escape, so the caller's encoder decides
  that. The byte shape of `kalfa doctor --json` as a whole (indentation,
  HTML escaping, a nil `Checks` printing `null` where the TypeScript prints
  `[]`) is not settled here. The task that ports `RunDoctor` and the CLI
  owns it.
- `DoctorOptions{Cwd, ConfigPath, PlanPath string; Probe func(ctx, binary)
  (ProbeResult, error)}`. `""` paths mean "not given", following
  `config.LoadConfig`'s `explicit == ""`. A nil `Probe` means `ProbeCli`. An
  error from `Probe` is the rejected Promise that `safeProbe` turns into a
  value.
- `isExistingFile` treats any stat error as "no file". It does not escalate
  non-ENOENT errors as the TypeScript's throw does.

## Consequences
`RunDoctor` (next task) wraps `ProbeCli` as
`func(ctx, b) (ProbeResult, error) { return ProbeCli(ctx, b), nil }` when
`Probe` is nil. A caller cannot pass an explicit empty `--config ""` and
have it differ from "not given", but the CLI already drops empty values
(`opts.config ? … : {}`). A stat failure such as EACCES on a PATH directory
reads as "not found" in Go. The TypeScript throws there, and doctor's guard
would report `check errored`. This only affects broken PATH entries.

## Alternatives considered
- Pointers for every optional field, as ADR 0238 does for autopilot
  settings. Rejected because nothing here distinguishes `""` from absent,
  and pointers would make the tests and the next task's literals noisy.
- A seam of `func(ctx, string) ProbeResult` that recovers panics.
  Rejected: in Go an error is the natural counterpart of a rejection, and
  panics are not.
