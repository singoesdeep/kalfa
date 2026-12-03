# 0021. Status lines quote, git-style, any path that could blur a line or rename boundary

- **Status:** accepted
- **Task:** F1.5
- **Reversal cost:** trivial

## Context
This supersedes [0015](./0015-git-status-is-parsed-into-entries-and-callers-take-entries.md),
but only its rule that `formatStatusLine` prints paths "verbatim (never quoted)". The
rest of 0015 stands: one parser, `StatusEntry` with verbatim paths, callers taking
entries.

Review finding 20261203-124337:R2:1 showed that verbatim paths make formatted status
lines ambiguous. `src/plan/replan.ts` fingerprints the tree as
`git.statusLines(cwd).join('\n')` before and after the planner runs. A path holding a
line break (`one\nD  two`, legal in a git index and on Linux disks) formats to a line
that equals two ordinary lines joined, so a planner that swaps the two entries for the
one goes undetected and its change rides into the next `git add --all` commit. A path
holding ` -> ` blurs a rename line the same way. The runner's own before/after sets
(`src/runner/runner.ts`, `restoreTree` in `src/runner/lanes.ts`) compare the same lines.

The suggestion allowed either escaping in the formatted line or comparing a separate
serialization of the entries.

## Decision
`formatStatusLine` (src/git/git.ts) passes each path through `quoteStatusPath`:

- A path is printed verbatim unless it holds a control character (U+0000–U+001F,
  U+007F), a `"`, a `\`, or either of the substrings ` ->` or `-> `. Checking for the
  three-character halves, not the whole ` -> `, also catches a separator that would
  straddle the boundary: `a ->` renamed to ` b` and `a` renamed to `->  b` would both
  read `R  a -> ->  b` otherwise.
- Otherwise it is printed as a double-quoted C string, as git quotes paths without
  `-z`: `\n`, `\t`, `\r`, `\"`, `\\`, and any other control character as a three-digit
  octal escape `\ooo`. Non-ASCII is never escaped.
- `origPath` and `path` of a rename are quoted independently.

Every existing caller — the replan check, the runner's before/after sets,
`restoreTree`, and the printed warnings — keeps using `statusLines`/`formatStatusLine`
unchanged and gets the unambiguous form. `StatusEntry` paths stay verbatim.

## Consequences
Distinct statuses now always give distinct `statusLines(...).join('\n')` strings: no
line contains a raw line break, a raw path never begins with `"`, and the only ` -> `
outside quotes is the rename separator. The cost is that a few harmless names (`a->
b`, `x ->y`) are quoted too. Ordinary paths, including spaces and non-ASCII
(the point of 0015), print exactly as before, so no output most users see changes.

A printed line for an odd path is no longer the file's literal name; a human copying it
must unquote it, as with git's own output. Code that needs a real path must keep reading
`StatusEntry.path`, never parse a formatted line. The quoting is close to git's but not
byte-identical (git also quotes some bytes this does not), so the lines must not be
compared with git's non-`-z` output.

## Alternatives considered
- Compare `JSON.stringify(statusEntries())` in the replan check: exact, but fixes only
  that one caller; the runner and `restoreTree` compare formatted lines too and would
  keep the hole, and two notions of "the status" would coexist.
- Escape only line breaks: leaves the rename boundary ambiguous (`"a -> b" -> c` vs
  `a -> "b -> c"`), which the finding also names.
- Go back to git's own quoting (`status` without `-z`): reintroduces octal-escaping of
  every non-ASCII path, which 0015 removed on purpose.
