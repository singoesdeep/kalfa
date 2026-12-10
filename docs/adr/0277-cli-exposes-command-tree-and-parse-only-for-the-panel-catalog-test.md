# 0277. `internal/cli` exports `CommandTree` and `ParseOnly` so the panel's catalog test can check itself against the real CLI

- **Status:** accepted
- **Task:** T15
- **Reversal cost:** trivial

## Context
`tests/panel-commands.test.ts` checks the panel catalog against `buildProgram()` in two ways.
It walks the commander tree, comparing commands, option flags, kinds, help text, defaults and arguments.
It also parses every `buildArgv` result with the real program, all actions stubbed, and checks the
values the action receives. The Go CLI's tree and its commander-port parser are unexported
(`command`, `option`, `parseCommand`). The task requires that `internal/panel` never imports
`internal/cli` outside `_test` files, and an `export_test.go` in `internal/cli` is invisible to
`package panel_test`. So whatever the panel test reads has to be exported from `internal/cli`.

## Decision
`internal/cli/tree.go` exports two read-only functions:
- `CommandTree() []CommandInfo` builds a fresh program and returns every runnable leaf command in
  registration order. A group (`queue`) is walked into its subcommands and not listed itself, and
  the root's `--version` is left out. Each `CommandInfo` carries its `Path` words, its options as
  `OptionInfo{Flags, Long, Description, TakesValue, Negate, Default *string}` and its arguments as
  `ArgumentInfo{Name, Required}`.
- `ParseOnly(args) ParseResult` builds a fresh program and replaces every command's action,
  groups included, with a recorder, as the TypeScript `stub` does. It runs the real parser and
  returns the recorded calls (`Name`, `Args`, `Values` keyed by attribute name), the exit code
  and stderr.

`internal/panel/commands_test.go` is `package panel_test` and ports `catalogGaps` over
`[]CommandInfo`. The two "the CLI grows a command" cases append entries to the returned slice
instead of mutating a program.

## Consequences
The catalog test catches a Go CLI command or option that has no catalog entry or exclusion, and
any catalog argv the Go parser would refuse. `internal/cli` gains two exported functions whose
only caller is a test. They are cheap and have no side effects, but they are public API.
`CommandInfo` describes only what `catalogGaps` reads. A later check of other properties
(choices, conflicts, hidden options) must extend it. The "grows a command" cases test the gap
function on edited data, not on an edited live program. The Go tree has no API for adding
commands after the fact, which is the price of that shape.

## Alternatives considered
- Have `internal/panel` import `internal/cli`: forbidden by the task. It would also couple the
  server to the whole CLI.
- Duplicate the CLI's option list in the panel test: it would not catch drift, which is the
  whole purpose of the test.
- Return the nested tree from `CommandTree`: the panel only needs leaves, and every consumer would
  re-walk it.
- Run `cli.Run` for the parse-only check: it would execute real actions, and `queue add` would write
  to the checkout.
