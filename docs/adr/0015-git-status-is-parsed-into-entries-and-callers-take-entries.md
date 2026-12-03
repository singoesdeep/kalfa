# 0015. Parse `git status` into entries in git.ts, and have `uncommittedChanges` return entries instead of lines

- **Status:** superseded by 0020
- **Task:** R2
- **Reversal cost:** trivial

## Context
SPEC R2 asks for one parser of `git status --porcelain -z --untracked-files=all` exposing
`{ code, path, origPath? }`, with "no caller slicing a raw line any more", while allowing
`statusLines` to keep returning strings for callers that compare before/after or print.
It left open (a) what those strings look like now that `-z` gives unquoted paths and a
rename as two fields, and (b) how `uncommittedChanges`/`uncommittedWarning` in
`src/runner/workspace.ts` — whose warning needs paths but whose `string[]` interface was
consumed by `src/cli/main.ts` — should carry the parsed form.

## Decision
- `src/git/git.ts` exports `StatusEntry`, `statusEntries(cwd)` (reads through a new
  internal `gitRaw` that does not trim; `git()` is now `gitRaw().trim()`, so every other
  call returns exactly what it did), and `formatStatusLine(entry)`, which renders
  `XY path`, or `XY orig -> path` for a rename/copy, with paths verbatim (never quoted).
- `statusLines` = `statusEntries().map(formatStatusLine)`; `isClean` and `pendingFiles`
  are built on `statusEntries` (`pendingFiles` returns `entry.path`, the new path of a
  rename).
- `restoreTree(dir, before)` keeps its `Set<string>` of `statusLines` taken beforehand
  and compares each entry's formatted line against it, then acts on `entry.path`.
- `uncommittedChanges` returns `StatusEntry[]`; `uncommittedWarning` takes
  `StatusEntry[]` and formats lines itself. `src/cli/main.ts` preflight formats the lines
  it prints with `formatStatusLine`. The doctor clean-tree check filters entries by
  `isStatePath(entry.path)` and prints formatted lines.

## Consequences
Paths come from one place and match the file on disk, including spaces and non-ASCII.
Printed status lines now show unquoted paths (`?? türkçe dosya.txt` rather than the
octal-escaped form), and a status line for a path that git used to quote no longer equals
a line captured by an older Kalfa — harmless, since every before/after comparison is
taken within one process. Code that consumed `uncommittedChanges` as strings must now
format the entries; `main.ts` was the only such caller. A path containing ` -> ` makes a
formatted rename line ambiguous to a human reader, but no code parses those lines any
more.

## Alternatives considered
- Keep `uncommittedChanges` returning lines and re-parse them in `uncommittedWarning`:
  rejected, it is exactly the raw-line slicing the spec removes.
- Return both lines and entries from `uncommittedChanges`: more surface for no gain.
- Change `restoreTree` to take a set of entries or paths: would change the runner's call
  site and comparison semantics; comparing formatted lines preserves the existing
  "unchanged since before" behaviour exactly.
