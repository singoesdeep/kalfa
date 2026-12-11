# 0224. A journal line that is JSON `null` fails `RenumberMapFor` and `ReadRunFindings`, as the TypeScript throws

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
`renumberMapFor` and `unrecordedLanding` in `src/followup/followup.ts` parse
each journal line inside a `try` but read `event['type']` outside it. A
line that parses to `null` makes V8 throw
`TypeError: Cannot read properties of null (reading 'type')`. That error
escapes `readRunFindings`, and `followup()` prints
`kalfa: Cannot read properties of null (reading 'type')` and exits 1. Every
other unparseable or non-object line is skipped. This is a TypeScript bug:
the runner never writes such a line, and skipping it would be the
consistent behaviour.

## Decision
Port the bug, as the ground rules require. Both functions read the journal
through one helper, `journalEvents`. It returns
`errors.New("Cannot read properties of null (reading 'type')")` for a line
that is JSON `null`, and `RenumberMapFor` and `ReadRunFindings` return that
error. The code carries `// TODO(port): ADR 0224`.
`TestRenumberMapForFailsOnANullJournalLine` pins the behaviour.

## Consequences
- The Go and TypeScript `kalfa followup` fail the same way on such a
  journal.
- Fixing it later means changing both implementations, or deciding the Go
  port diverges. Either way, supersede this record.

## Alternatives considered
- Skip `null` lines like other non-objects: rejected for now. It is the
  better behaviour, but no test pins the fix, so the ground rules say to
  port the bug.
- Panic, as ADR 0177 does for `ToolEventsFromLine`: rejected. Here the
  TypeScript throw is caught by `followup()` and reported as an ordinary
  failure, which an error models directly.
