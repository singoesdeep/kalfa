# 0232. `Followup` returns `(1, err)` where `followup()` lets an exception escape, and keeps the files it wrote before it

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
`followup()` in `src/followup/followup.ts` catches some failures itself and
prints them as `kalfa: <message>` with exit code 1: no run, a missing run
directory, an unreadable state for the default run, an unreadable review
artifact, a malformed ledger, and the plan file refusal. Others are not
caught and escape as exceptions: `mergeIntoLedger` rejecting an added entry,
`runCostUsd` failing on a journal it cannot read (through the trend line,
ADR 0231), and any filesystem error from `writeLedger`, `mkdirSync` or
`writeFileSync`. The task prescribes `Followup(opts) (int, error)` and says a
throw becomes the error with the same message, but not which exit code goes
with it, nor what happens to files written before a late throw.

## Decision
- A failure the TypeScript catches is printed through `opts.Write` exactly as
  the TypeScript prints it, and `Followup` returns `(1, nil)`.
- A failure the TypeScript lets escape is returned as `(1, err)`, with
  nothing printed for it. The caller (the G5 CLI) prints it as it prints any
  other escaped error.
- The order of reads and writes is the TypeScript's: every check that can
  refuse (the round cap, including its trend line, and the plan file test)
  runs before the first write, so a refusal writes nothing. After the ledger
  is written, a later failure (writing the findings document, building the
  plan, writing the plan, the trend line of the summary) leaves the files
  written so far in place, as the TypeScript does. No rollback is added.

## Consequences
- A caller must check the error before trusting the exit code; the code is 1
  whenever the error is non-nil, so a caller that only looks at the code
  still sees a failure.
- The partial-write window after the ledger is written is the TypeScript's,
  not new: a filesystem failure there can leave a ledger without its
  findings document or plan, and rerunning followup (idempotent) repairs it.

## Alternatives considered
- Print escaped errors with `kalfa: ` inside `Followup`: rejected, the
  TypeScript does not, and the CLI would then print them twice.
- Return `0` with the error: rejected, a caller reading only the code would
  take a failed follow-up as a success.
- Write to temporary files and rename them all at the end: rejected, it
  changes behaviour the specification does not ask to change.
