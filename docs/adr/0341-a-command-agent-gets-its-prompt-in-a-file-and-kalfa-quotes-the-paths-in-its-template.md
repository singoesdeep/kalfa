# 0341. A command agent gets its prompt in a file, and Kalfa quotes the paths in its template

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context

`docs/BEYOND-TESTS.md` B2 adds provider `command`: a template the user writes,
run through a shell. The task fixed the placeholders and that Kalfa quotes the
paths. It left open what counts as a placeholder when shell syntax also uses
braces, how to quote a `%` for `cmd.exe`, which failures are Go errors, and
whether to reuse `RunProcess`, which differs from a gate's runner.

## Decision

- A placeholder is `{name}`, the name starting with a letter and going on with
  letters, digits, `_` or `-`. `${name}` belongs to the shell: it is neither
  replaced nor rejected, and does not count as a required placeholder. Other
  braces are left alone. `config.ExpandCommand` is the one scanner, used by
  both the validation and the invoker, in one pass.
- On POSIX a path is put in single quotes. On Windows it is put in double
  quotes, with each `%` outside them as `^%`, because `cmd.exe` expands
  `%NAME%` inside quotes. Paths are always quoted, even without a space.
- `RunProcess` is split: its second half, `runCmd`, runs any `exec.Cmd`.
  The command agent uses it with no stdin, a kill of the whole tree
  (`Descendants` and `Fallback`, as gates do), and a kill when the context was
  already done. `claude` and `codex` keep their behaviour.
- The prompt file is `prompt.txt`, the system prompt first with the separator
  the codex branch uses.
- No command, no `OutputDir`, one that cannot be created, and an already
  cancelled context give a failed run without starting anything. A missing
  working directory or a shell that cannot start is a Go error, as in the
  other branches.
- `ProviderFailure` is never set, and the cost is unknown on every path.
- A relative `OutputDir` is relative to `Cwd`. `Width` and `Height` are passed
  as they are, 0 included.

## Consequences

- What `kalfa validate` accepts is what the invoker expands.
- The reported command line can be pasted into a shell, but its prompt file is
  gone once the run ends.
- A generator that is rate limited or not installed is an ordinary failure: it
  uses up attempts instead of waiting or stopping the run.
- Quotes the user puts around a placeholder break paths with spaces. Only the
  guide says so; validation does not look for them.
- The caller must fill `Width` and `Height`; a template that uses them gets 0
  otherwise.

## Alternatives considered

- **Passing the paths in environment variables**: no quoting problem, but the
  reported command line could not be run by hand.
- **Reusing `QuoteForCmd`**: it leaves `%NAME%` in a path to be expanded.
- **Exporting the runner in `internal/gates`**: `internal/agents` would depend
  on gates for one function, and gate output is one stream where an agent's is
  two.
- **Classifying stderr as a provider failure**: the patterns are for claude's
  and codex's messages, and a false match would stop the whole run.
