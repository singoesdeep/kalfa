# 0247. The Go CLI keeps its tree in cobra but parses argv with a port of commander's parser

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
Every line the CLI prints must match commander 12. Several commander
behaviours, all pinned by `testdata/parity/cli/errors/expected.json`, cannot be
produced by cobra's routing or pflag's parsing:
- the root scans the whole argv for its own options, so `kalfa run -V` and
  `kalfa run -p -V` print the version;
- once an unknown option is seen, the rest of argv is "unknown" and is checked
  only after help (`run --bogus --help` prints help), after conflicts
  (`auto --resume --plan p --bogus` reports the conflict) and before missing
  arguments;
- custom argument parsers and `.choices()` run while scanning, in argv order;
- `.conflicts()` reports in declaration order, and only for values whose
  source is the command line, not a default;
- `-vx` expands to `-v -x`; `--opt=value`; `help [command]`, `help bogus`
  (root help on stderr, exit 1) and bare `queue` (its help on stderr, exit 1);
- the `error: ...` texts and the `(Did you mean ...?)` edit-distance
  suggestions.

## Decision
- Every command is a `*cobra.Command` (`Use`, `Short`, `Version` on the root,
  `RunE`), added with `AddCommand`, with `DisableFlagParsing`,
  `SilenceErrors`, `SilenceUsage`, `Args: cobra.ArbitraryArgs`, the default
  completion command disabled, and no-op `SetHelpFunc`/`SetUsageFunc` plus a
  pass-through `SetFlagErrorFunc`. cobra's `Execute` is never called: it would
  route and add its own help command.
- Next to each cobra command, `internal/cli/commander.go` keeps commander's
  declarations: `option` (flags string parsed as `splitOptionFlags` does,
  default, choices, parser, conflicts), `argument` (`<x>`/`[x]`) and the
  subcommands, all in registration order. Commands declare themselves with
  `c.option(flags, description).withDefault(...)`, `.withChoices(...)`,
  `.withParser(...)`, `.withConflicts(...)` and `c.argument(spec, description)`,
  mirroring the TypeScript calls one for one.
- `parseOptions`, `_parseCommand`, `_dispatchSubcommand`,
  `_dispatchHelpCommand`, the conflict check, `unknownOption`,
  `unknownCommand`, `missingArgument` and `suggestSimilar` are ported line for
  line. Help output ports `Help.formatHelp` and `Help.wrap` (ADR 0246).
- When parsing reaches an action, the parser calls the leaf's cobra `RunE`
  with commander's `this.args`. The action reads values from an
  `*Invocation`: `Args`, `Value/String/Bool(attr)` keyed by commander's
  attribute names (`maxRounds`, `interview`, `runId`), and `Source(attr)`
  (`"default"`, `"cli"`, or `""` for undefined). Strings stay strings, flags are
  bools, `--no-x` stores false under `x`, and a custom parser's result is
  stored as returned (`parseRounds`/`parsePositive` give `int`, `parseCost`
  `float64`).
- Commander exits (help, version, parse errors) write their output and return
  `*ExitError{Code}`; `Run` turns that into the exit code.
- Excess positional arguments are accepted, as in commander 12. gc's `--keep`
  and `--older-than` checks run in its action (as in gc.ts), so they are not
  parse errors and have no cases in the errors goldens.

## Consequences
- Byte parity with commander's parse-time output is tested against 78 argv
  cases and every help page.
- Later tasks fill in actions without touching declarations, reading values
  through `Invocation`, not `cmd.Flags()`; pflag sets are empty.
- Only the commander features this program uses are ported: no env-var
  options, presets, variadic options, aliases, hidden options, positional
  options or pass-through. A new declaration using one of those needs the
  parser extended first.
- `suggestSimilar` sorts with byte order instead of `localeCompare`; equal for
  the lower-case ASCII names used here.

## Alternatives considered
- cobra/pflag parsing with `SetFlagErrorFunc` rewriting messages: pflag stops
  at the first error, has no "unknown is checked after help and conflicts"
  order, no root-wide option scan and no commander suggestions, so several
  goldens could not match.
- No cobra at all: GOPORT.md names cobra as the CLI library, and keeping the
  tree in cobra leaves later tasks a conventional place for command metadata.
