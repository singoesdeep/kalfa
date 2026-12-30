# 0355. CI scripts are split strictly, what is unclear is skipped, and a skipped script is kept whole

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
`kalfa audit` runs the CI commands that `internal/audit` recognises on the
user's machine. The task fixes the allowlist and most of the parsing, but
leaves open what to do with shell text its rules do not name, what a skipped
script of several lines is called, and how far some rules reach.

## Decision
Where the task is silent, the command is skipped rather than run. The rules for
`go run` and for `mvn` and `gradle` also narrow what the task states:

- A script whose quoted string does not end on its line is skipped whole, as
  one with a heredoc is. So is one with `until`, `select` or `name()`.
- A parenthesis outside quotes counts as shell syntax. `pushd` and `popd`
  count as `cd`.
- A refused flag is also refused quoted and as `--flag=value`, except
  `--flag=false`.
- `go run ./<path>` is refused when the path or the step name has one of the
  words refused in script names (deploy, publish, ...).
- A script name with a slash is a file and is refused. `make` and `just` take
  the target and nothing else.
- `mvn` and `gradle` are refused when they name any goal or task beside the
  known ones, so `mvn verify deploy` is no test.
- A `shell` inherited from `defaults.run` counts like the step's own. A shell
  is judged by its program, so `bash -e {0}` is bash.
- A working directory that starts with `~`, or has a colon, a quote or a `%`,
  is skipped like an absolute one.

A script skipped whole has its full text, newlines included, as
`Skipped.Command`. An unusable CI file has an empty one and is listed once per
file, also when it cannot be read. `DetectCI` returns an error only for an
unreadable root, as `Detect` does.

Each command has the line it starts on, also after a continued `&&`. In a
folded scalar every command has the scalar's first line, because decoding
loses the others.

## Consequences
- Real checks are missed: `make -j4 test`, `gradle :app:test`,
  `uv run --frozen pytest`. They show up as skipped, with the reason.
- A real `go run` check is missed when its step name has a refused word, as in
  "Test the release build".
- Whoever prints `Skipped.Command` has to handle several lines.
- A `cd` on a line of its own does not affect the next lines, as the task has
  it. Such a command is run from the wrong directory and may fail there.
- `pnpm lint` in CI and `pnpm run lint` from package.json stay two candidates:
  only `<manager> test` is normalised.

## Alternatives considered
- **A shell parser.** A module dependency, to understand scripts that the audit
  should not run anyway.
- **The first line as the name of a skipped script.** Most start with
  `set -euo pipefail`, so removing duplicates would drop different scripts.
- **Accepting any `mvn` or `gradle` command that has a check among its goals.**
  It would run the deploy next to it.
