# 0166. `FilesChangedSince` keeps the TypeScript's trim of its NUL-separated output

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
`filesChangedSince` in `src/git/git.ts` reads `git diff --name-only -z` and
`git ls-files --others --exclude-standard -z` through the trimming `git()`
runner. `-z` exists to print paths verbatim, but `String.prototype.trim`
then strips JavaScript whitespace from the start of the first path and the
end of the last one, so a file named ` a.txt` or `a.txt ` is reported under
a name that does not exist. That is a bug in the specification.

## Decision
Port the behaviour as is: `FilesChangedSince` calls the trimming runner
(`jsstr.Trim`) on both outputs, then splits on NUL, drops empty fields and
deduplicates keeping the first occurrence, tracked before untracked. The
call carries a `// TODO(port):` comment naming this record.

## Consequences
- Go and TypeScript report identical file lists for every input, which the
  port's parity rule requires.
- The bug survives into Go: a changed file whose name starts (when first) or
  ends (when last) with whitespace is reported under the wrong name. Fixing
  it means switching both implementations to the raw runner, ideally with a
  test that pins the fix.

## Alternatives considered
- **Use the raw runner in Go only.** Rejected: the TypeScript is the
  specification and no test pins the fix; the two would disagree.
