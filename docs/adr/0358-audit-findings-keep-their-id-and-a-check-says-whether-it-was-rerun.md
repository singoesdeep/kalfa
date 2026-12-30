# 0358. Audit findings keep one id per command and problem, and a check result says whether it was run again

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
The report has to say `no` or `not checked` for a check that is not flaky.
`CheckResult` did not say which: a passing test looks the same with and
without a second run. Only the names of its log files differ, and there are
none when no log directory is given or a log cannot be written.

`FindingIDs` gets entries and results but no ledger, and the task leaves open
whether those entries are the new ones or a whole ledger. It is also open
what the report shows for a check that did not really run, and what counts as
a test command.

## Decision
- `CheckResult` has a field `Rerun` (`rerun`, absent when false), set by
  `runCheck` after the second run. The report's flaky column is `yes` for a
  flaky check, `no` with `Rerun`, and `not checked` otherwise.
- `Findings` returns an entry for every broken check, also when the ledger has
  its id. `followup.MergeIntoLedger` skips those.
- `FindingIDs` finds a check's entry by its base id, alone or followed by
  `:<n>`, and passes over fixed entries. So it takes what `Findings` returned
  as well as a merged ledger.
- A check that starts to fail after being flaky, or the other way round, is
  another problem and gets another id.
- A check that needs setup has no time and an unknown peak in the report,
  like one whose tool is missing: its numbers say nothing (ADR 0356).
- An e2e command counts as a test command under `## Risks`.
- Output in the report and in messages has its ANSI codes and control
  characters removed.

## Consequences
- An open finding keeps the message of the audit that found it. A later audit
  with another error for the same command does not update it.
- Changing a command, even by a space or by moving it to another directory,
  makes a new finding. The old one stays open until someone settles it.
- Results stored without `rerun` read as `not checked`.
- A command's output may hold a line equal to one of the report's headings,
  inside its fenced block. Whoever reads the headings has to skip fences.

## Alternatives considered
- **Reading `-rerun` from `LogPaths`.** It says `not checked` for a check that
  was run twice whenever its logs were not written.
- **Leaving known ids out of `Findings`.** `FindingIDs` would then miss the
  findings that are already in the ledger.
