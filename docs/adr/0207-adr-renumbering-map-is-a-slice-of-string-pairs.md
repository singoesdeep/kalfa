# 0207. `ApplyAdrRenumbering` takes `[]AdrRenumbering`, a slice of `{From, To}` string pairs, for both the file-name and the bare-number map

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
In `src/adr/adr.ts`, `applyAdrRenumbering(text, mapping)` reads its map in two
forms: `{ from: '0007-cache.md', to: '0009-cache.md' }`, as `renumberAdrs` in
`src/runner/lanes.ts` returns it and as the `adrs_renumbered` journal event and
`decision.json` store it, and a bare `{ from: '0007', to: '0009' }` (the test
"accepts bare numbers as the map"). Both are the same TypeScript type with
different string contents, told apart at run time by `RENUMBER_SIDE`. The task
asked for a Go signature that keeps both inputs expressible.

## Decision
`AdrRenumbering` is a struct of two strings, `From` and `To`, with JSON tags
`from` and `to`, and the signature is
`func ApplyAdrRenumbering(text string, mapping []AdrRenumbering) string`.
Each side is trimmed with `jsstr.Trim` and matched with the TypeScript's
`RENUMBER_SIDE` (`^(\d{4})(?:-(.+?))?(?:\.md)?$`, case-sensitive, `.` excluding
the four JavaScript line terminators). A side that does not match is skipped,
as in the TypeScript. The form is decided by what the string holds, not by
the Go type. `CitesAdr(text, num string) bool` uses the same matcher.

`ADR_REFERENCE` has two lookaheads (`\.(?=\w)` and `(?!\d)`), which RE2 does
not support, so it is a hand-written scanner (`adrReferences`). It tries the
three alternatives in order at each position, leftmost first. The link
alternative backtracks over `<?` and `(?:[^)\s]*[\/])?` the way a backtracking
engine would, and `\s` is JavaScript's set (`jsstr.IsSpace`).

## Consequences
- The journal event's and `decision.json`'s `{from, to}` objects decode
  straight into `[]AdrRenumbering`, so the lanes port (G3) can pass what it
  reads with no conversion.
- Nothing in the type stops a malformed side. That matches the TypeScript,
  which skips it silently, but a caller gets no error for a typo in a map.
- The scanner is code to maintain instead of one regexp. The parity cases in
  `testdata/parity/adr/` (backtracking to an earlier slash, `<…>` links,
  `.MD`, word boundaries, five-digit numbers) are what keep it matched to the
  TypeScript.

## Alternatives considered
- **`map[string]string`**: loses the order of the pairs. When two entries
  share a number with no slug, the TypeScript uses the first one in the list.
  It also cannot hold two entries with the same `from`.
- **Two functions or a sum type (file-name pairs vs number pairs)**: these
  split one TypeScript function in two. The TypeScript also accepts a mixed
  list, and the caller would have to classify each pair before
  `RENUMBER_SIDE` does it anyway.
- **A rewritten RE2 pattern without lookaheads**: `\.(?=\w)` can be spelled
  as `(?:\.\w)` inside the loop, but `(?!\d)` cannot be done without
  consuming the next character. That character may start the next match
  (`ADR 0007]` followed by a link), and a global scan would then skip it.
