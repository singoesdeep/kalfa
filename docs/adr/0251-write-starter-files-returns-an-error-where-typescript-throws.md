# 0251. `WriteStarterFiles` returns `([]StarterFile, error)`, and `kalfa init` prints nothing but the error when it fails

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
The task spelled the result as `[]StarterFile`. The TypeScript's
`writeStarterFiles` throws when `mkdirSync` or `writeFileSync` fails, and the
`init` action builds the whole list before printing any `wrote`/`skipped`
line, so a failure prints only the escaped exception.

## Decision
`initfiles.WriteStarterFiles(cwd, force, codexAvailable)` returns
`([]StarterFile, error)`. On the first mkdir or write error it stops and
returns `nil` and the error; files before the failing one stay written, as in
the TypeScript. `codexAvailable` is always passed explicitly (the TypeScript
defaults it to `codexOnPath(cwd)`). The `init` action returns the error
before printing anything, and `Run` prints `kalfa: <err>` and exits 1
(ADR 0248).

## Consequences
Output on failure matches the TypeScript's shape (no partial list), though the
error text is Go's, not Node's. Callers must handle the error.

## Alternatives considered
Panicking would mirror a throw but escape `Run`'s error handling. Returning
a partial list with an error would let the CLI print lines the TypeScript
never prints.
