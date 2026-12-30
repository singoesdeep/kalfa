# 0361. The panel lists `kalfa audit` as an exclusion

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
The task says not to add audit to the panel (`internal/panel/commands.go`). A
test there fails for every CLI command that is neither in the panel's catalog
nor in its list of exclusions (ADR 0277).

## Decision
`panel.Excluded` has an entry for `audit` with a reason. The catalog has none, so
the panel neither shows nor runs the command.

## Consequences
- The panel's walk over the CLI keeps catching commands nobody decided about.
- Offering the audit in the panel later means moving it to the catalog.

## Alternatives considered
- **Leaving the file alone.** The panel's test fails.
- **An exception in the test.** The exclusions exist to hold exactly this, with
  the reason.
