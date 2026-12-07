# 0124. The queue commands use `kalfa.queue.json` in the current directory, with no search for a repository root

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
docs/QUEUE.md says `kalfa.queue.json` lives "at the repository root". It also
says the `queue` commands run no git and must work outside a git repository.
That rules out finding the root with `git rev-parse`, and the spec does not
say how else to find it.

## Decision
`readQueue(cwd)` and `writeQueue(cwd, …)` work on
`<cwd>/kalfa.queue.json`, and every `kalfa queue` subcommand passes
`process.cwd()`. Nothing walks up to a parent directory.

`--spec <path>` is checked against the same directory. It must be a relative
path with no `..` segment, and `statSync` must report it as a regular file.

This is how `kalfa plan`, `kalfa validate` and `kalfa run` already find
`kalfa.plan.json`.

## Consequences
- Running `kalfa queue` from a subdirectory of the checkout reads or creates a
  separate queue file in that subdirectory.
- The later `kalfa auto --queue` engine has to read the queue from the
  directory it runs in, as it already does for the plan.

## Alternatives considered
- Walk up to the nearest `.git` entry. The commands would then behave
  differently inside a repository and outside one, and no other kalfa command
  locates its files this way.
- Use `git rev-parse --show-toplevel`. The spec forbids running git in these
  commands.
