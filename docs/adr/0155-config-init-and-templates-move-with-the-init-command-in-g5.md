# 0155. `src/config/init.ts` and `src/config/templates.ts` move to Go with the `init` command in G5, not with `internal/config`

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
docs/GOPORT.md maps each `src/<dir>` to one `internal/<package>`, which
would put all of `src/config/` into `internal/config` in G1. But
`init.ts` and `templates.ts` are not part of loading or validating
`kalfa.yaml`. They write the starter `kalfa.yaml` (and its comments, byte for
byte) that `kalfa init` creates, choosing a codex or claude reviewer by what
is installed. Their only caller is the `init` CLI command, which is ported in
G5 with the rest of the CLI. T2 ports the schema only, and the loader
(`load.ts`) belongs to a later task.

## Decision
`internal/config` in G1 holds the schema (`schema.go`, `parse.go`), its
constants and the RegExp checker that the schema needs. `init.ts` and
`templates.ts` are not ported now. They are ported together with the `init`
command in G5, into `internal/config` (or next to the command, if G5 finds
that a better fit). Their tests (`tests/reviewer-setup.test.ts`,
"kalfa init picks the reviewer by what is installed", and the template
cases) move with them.

## Consequences
G1 does not carry a template that nothing calls, and the template text,
which has to match the TypeScript byte for byte, is ported once against the
command that prints it. Until G5, the Go code cannot write a starter config.
Whoever ports `init` must also port the template parity test: every template
must parse with `config.Parse` with no issues, as
"produces templates the loader accepts, with the new policy fields" checks
in TypeScript.

## Alternatives considered
- **Port them now with the schema.** This adds untested-by-caller code and
  a large string constant to G1, and the CLI wiring that decides which
  template to write (the codex probe) does not exist in Go yet.
- **Put them in a separate `internal/initcmd` package.** That breaks the
  one-package-per-`src`-dir rule for no gain. G5 can still decide this when
  it sees the command.
