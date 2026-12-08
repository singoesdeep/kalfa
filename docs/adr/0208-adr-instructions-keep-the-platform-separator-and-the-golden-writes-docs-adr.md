# 0208. `AdrInstructions` keeps the TypeScript's mixed `docs\adr/` on Windows, and the adr parity golden writes `ADR_DIR` as `docs/adr`

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
`adrInstructions` in `src/adr/adr.ts` builds the file name as
`` `${ADR_DIR}/${padded}-<short-kebab-slug>.md` ``, where `ADR_DIR` is
`join('docs', 'adr')`. On Windows that is `docs\adr/0007-<short-kebab-slug>.md`,
with one separator of each kind, and every builder prompt on Windows carries
it. A golden generated on Windows would hold `docs\adr/` and one generated on
POSIX `docs/adr/`. CI runs the Go tests on both, so a raw golden fails on
one of them. The `<PATH>` placeholder rule in `testdata/parity/README.md`
covers absolute paths only, not this relative one.

## Decision
- `adr.Dir` is `filepath.Join("docs", "adr")`, and `AdrInstructions` writes
  `Dir + "/" + padded`. This ports the mixed separator as written, with a
  `// TODO(port):` naming it.
- `scripts/parity.mjs` writes each `adrInstructions` text with every
  occurrence of `ADR_DIR` replaced by `docs/adr` (a no-op on POSIX).
- `internal/adr/parity_test.go` does the reverse on the golden: it replaces
  `docs/adr` with this platform's `adr.Dir` and compares exactly. It does not
  normalise the Go output. A Go port that hard-coded `docs/adr` or
  `docs\adr\` would still fail on Windows.

## Consequences
- The golden is byte-identical whichever platform runs `npm run parity`.
- The substitution assumes `docs/adr` appears in the instructions only as
  `ADR_DIR`. True of the text today; a later edit that puts a literal
  `docs/adr` in it would be rewritten on Windows and need a different scheme.
- The Windows prompt keeps its odd mixed separator until the TypeScript
  changes it. Fixing it in Go alone would break byte parity of the builder
  prompt.

## Alternatives considered
- **A `<ADR_DIR>` placeholder in the golden**: just as strict, but the golden
  would no longer read as the POSIX output, and nothing else in
  `testdata/parity` uses one.
- **Normalising the Go output** (`docs\adr` → `docs/adr` before comparing):
  hides a Go port that is wrong on Windows.
- **Always writing `docs/adr/` in Go**: changes the Windows prompt, against
  "port the bug".
