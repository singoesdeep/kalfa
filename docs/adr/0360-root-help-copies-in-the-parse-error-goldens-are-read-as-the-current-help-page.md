# 0360. The root help page inside the parse-error goldens is read as the current help golden, and is no longer edited for a new command

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
`kalfa audit` adds an entry to the root help page. The page is recorded in
`testdata/parity/cli/help/kalfa.txt`, and again inside several cases of
`testdata/parity/cli/errors/expected.json` (`kalfa`, `kalfa --help`,
`kalfa help` and others). ADR 0321 edited both when it added `service`. This
task allows only the two help pages to change under `testdata/parity`, and
`TestParseErrorGoldens` fails without a change somewhere.

## Decision
- `expected.json` stays as it is. `TestParseErrorGoldens` replaces the recorded
  root page with `help/kalfa.txt` before it compares, as it already does with
  the recorded version (ADR 0308). All comparisons stay byte for byte.
- The test first checks that `help/kalfa.txt` without its `audit` entry equals
  the recorded page, so nothing else in the page can change unnoticed.
- This replaces the part of ADR 0321 about editing the pages in
  `expected.json`. The rest of that record stands, and so does ADR 0307: this
  record is the one that says why `help/kalfa.txt` changed and
  `help/kalfa-audit.txt` was added.

## Consequences
- The root page has one golden to update.
- The next new command has to be added to the pattern in the test that takes
  entries out of the page.
- `expected.json` read on its own shows an outdated root page.

## Alternatives considered
- **Editing `expected.json`, as ADR 0321 did.** The task rules it out.
- **Replacing the page without the check.** A changed description of another
  command would then need only one golden edit, and nothing would point it out.
