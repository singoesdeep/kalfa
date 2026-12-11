# 0248. An action error that is not an ExitError prints `kalfa: <err>` and exits 1

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
In the TypeScript CLI an exception an action does not catch escapes
`parseAsync` and Node prints its stack trace and exits 1. Go has no
equivalent, and printing a Go stack would be noise matching nothing. Actions
that already handle their errors write `kalfa: <message>` themselves through
`fail` and return `*ExitError`.

## Decision
`cli.Run` maps the result of parsing and the action: `nil` to 0,
`*ExitError` (found with `errors.As`) to its `Code` without printing anything,
and any other error to `kalfa: <err.Error()>\n` on stderr with exit code 1.

## Consequences
- An error an action forgot to handle still reaches the user as one line in
  the CLI's usual format, with the same exit code Node would give.
- The Go CLI never prints a stack trace, so the TypeScript's trace lines for an
  uncaught error have no Go counterpart; parity tests must not pin them.
- Actions that need another exit code (2, 3, 130) return `&ExitError{Code: n}`
  after writing their own output.

## Alternatives considered
- Panicking or printing the error with `%+v`: mimics a crash but matches no
  TypeScript output and helps no user.
- Requiring every action to return only `*ExitError`: makes a missed case
  silent instead of visible.
