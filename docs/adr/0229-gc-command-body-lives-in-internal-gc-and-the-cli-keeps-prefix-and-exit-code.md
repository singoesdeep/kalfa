# 0229. The body of `kalfa gc` lives in `internal/gc` as `RunCommand`; the CLI keeps the `kalfa: ` prefix and the exit code

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
In the TypeScript, `runGc` (the command's body) sits in `src/cli/gc.ts`, next to
the commander wiring that prints `kalfa: <message>` and sets
`process.exitCode = 1`. The Go port has no CLI package for gc yet; G5 adds the
cobra commands. The body had to land somewhere before that, with tests that
port the `runGc` cases of `tests/gc.test.ts`, and it was open which package
owns it and where the error formatting goes.

## Decision
- `internal/gc/command.go` ports `runGc`, `describePlan`, `parseCount` and
  `parseDays` as `RunCommand(cwd, CommandOptions, write, Seams) error`.
- `CommandOptions` mirrors `GcCliOptions`: `Keep` and `OlderThan` are `*string`
  (nil = flag not given), `Artifacts` is `*bool` (nil = neither `--artifacts`
  nor `--no-artifacts`), `Yes` and `JSON` are plain booleans.
- `Seams` carries `Now`, `IsAlive` and `ProtectedRunIDs` (a slice, turned into
  `Options.ProtectedRunIDs`' map).
- Errors (a kalfa.yaml that fails to load, a bad flag, a failed plan) are
  returned unwrapped, with exactly the TypeScript `Error.message`. G5's cobra
  command writes `kalfa: ` + the message + `\n` to stderr and exits 1; it adds
  nothing else.
- JSON output goes through `json.Marshal` and `jsstr.StringifyIndent(…, "  ")`
  plus `\n`, so escaping and layout match `JSON.stringify(x, null, 2)`.
- An all-digit `--keep` too large for an `int` is accepted and saturates to
  `math.MaxInt`, which keeps every run, as `Number()`'s huge value does. The
  `among the newest <n> finished runs` reason then names 9223372036854775807
  where the TypeScript names `Number(value)` (e.g. 100000000000000000000).
  Marked `TODO(port): ADR 0229`.

## Consequences
- The cobra command in G5 is a thin wrapper: flag parsing into
  `CommandOptions`, `os.Stdout` as the sink, the prefix and the exit code.
  Any wording change to gc's output happens in `internal/gc` only.
- `internal/gc` now imports `internal/config` for loading, which it already did
  for types; no new import cycle (the runner still must not import gc, ADR 0220).
- The prefix and exit code are not covered by the tests in `internal/gc`; G5
  must test them at the CLI.

## Alternatives considered
- **Put the body in the CLI package (`cmd/kalfa` or a future `internal/cli`).**
  This matches the TypeScript file layout, but that package does not exist yet,
  and its tests would need the gc fixture helpers, which live in `internal/gc`.
- **Return errors already prefixed with `kalfa: `.** Other callers (tests,
  a future autopilot use) would then have to strip it, and the TypeScript keeps
  the prefix in the action handler.
