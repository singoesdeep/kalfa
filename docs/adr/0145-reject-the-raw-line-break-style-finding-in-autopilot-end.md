# 0145. Reject the raw-line-break style finding in autopilot's end() and leave the two write() calls as they are

- **Status:** accepted
- **Task:** F1.2
- **Reversal cost:** trivial

## Context
Finding `20261207-110428:T10:1` (minor) says the two gc lines that `end()` in
`src/auto/index.ts` writes once the chain ends,

```ts
write(`gc: removed ${totals.worktrees} worktrees, freed ${formatBytes(totals.freedBytes)}
`);
...
write(`kalfa: warning: gc failed: ${errorMessage(err)}
`);
```

end their template literals with a raw line break where the surrounding
`write()` calls use `\n`. That is accurate. The finding also says the runtime
output is identical: template literals turn a CRLF or LF line break into LF,
in both the cooked and the raw string, so each call writes the same bytes as
the `\n` spelling would.

Every handled finding must be either `fixed`, with a regression test on the
real code path that fails without the fix, or `rejected` with an ADR. No test
run through `runAutopilot` can tell the two spellings apart, because the
output is the same. The existing assertions in `tests/auto.test.ts`, the
`gc: removed 2 worktrees, freed …` line match in "removes the worktrees of
older finished runs once the chain ends, and keeps every branch" and the
`kalfa: warning: gc failed: disk on fire` match in "reports a gc failure as a
warning and keeps the chain result", already pin what is written, and they
pass with either spelling.

## Decision
Reject the finding as having no defect to fix. Leave both `write()` calls
unchanged, so the code matches the `rejected` status in `kalfa.findings.json`.

## Consequences
- The style inconsistency stays in `end()`, and a later review may raise it
  again. A later task that touches these lines for another reason can change
  the spelling without a new record.
- The recorded behaviour, the text of the two gc lines, is still covered by
  the existing tests above.

## Alternatives considered
- **Apply the one-line style change and mark the finding `fixed`.** No test
  can fail before such a change, so this would break the rule that a fixed
  finding has a regression test that fails without the fix.
- **Add a test that reads `src/auto/index.ts` as text and looks for raw line
  breaks.** That tests the source text, not the code path, which the task
  forbids.
- **Apply the change and still mark the finding `rejected`.** The record and
  the diff would contradict each other.
