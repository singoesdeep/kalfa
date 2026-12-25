# 0340. A task's `output` follows the same rules on every OS, and a trailing slash marks a directory

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context

`output` must stay inside the repository and outside `.git` and `.kalfa`, and
an asset or design output may be a file or a directory. A plan written on one
OS may run on another, where `\`, `:`, letter case and trailing dots mean
different things. Default paths are built from the task id, and the id pattern
allows `..`, `.git`, a trailing dot and device names such as `NUL`. A plan
is checked before anything exists on disk, so nothing there tells a file from
a directory.

## Decision

`internal/plan/kinds.go` builds on `IsRepoRelativePath` and never asks the OS:

- `\` is read as `/`. `:` and control characters are refused, as is a segment
  of only dots and spaces.
- `.git` and `.kalfa` are refused as any segment, in any case, with trailing
  dots or spaces, and as the short names `git~1` and `kalfa~1`.
- `ProductPath()` returns a cleaned path with forward slashes that ends in `/`
  exactly when the output was written that way. The asset default ends in `/`.
- In a default path, characters of the id outside `A-Za-z0-9._-` and its
  leading and trailing dots become `-`, and a device name gets a leading `_`.
- The research slug is the ASCII letters and digits of the title, lower-case,
  at most 40 characters, or `research` when none are left.

The cross-field rules run in `(p *parser) task()`, not `refine`, so a replan's
payload is checked under the planner's own task indexes.

## Consequences

- A plan is valid or invalid everywhere alike, and a default path always
  passes the rules for a given one.
- A legal Linux file name holding `:` or `\` cannot be an output.
- An output without a trailing slash may turn out to be a directory; whatever
  executes these tasks has to accept both.
- The check is lexical. A link inside the repository can still lead out of it,
  so code that writes to the path must resolve it first.
- Ids such as `T1.` and `T1-` share a default asset directory, as do ids that
  differ only in case on a case-insensitive disk.
- A non-ASCII title loses its letters in the slug; the id still identifies it.

## Alternatives considered

- **`filepath` functions**: the answer would depend on the machine validating.
- **Dropping the trailing slash**: later code could not tell an intended
  directory from a file without an extension.
- **Refusing unsafe ids**: would make plans that load today invalid.
