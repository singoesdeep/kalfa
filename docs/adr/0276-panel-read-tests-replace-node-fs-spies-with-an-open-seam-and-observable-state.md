# 0276. The panel read tests replace node:fs spies with an `openFile` seam, the index's own counters and a journal held open without sharing

- **Status:** accepted
- **Task:** T14
- **Reversal cost:** trivial

## Context
Some of the ported cases assert through `vi.mock('node:fs')` and
`vi.spyOn(JSON, 'parse')`, and Go cannot do either:
- panel-data's 'reads only what was appended...' requires fewer than 100
  `JSON.parse` calls on the second overview poll;
- both cases in panel-docs-adr-read record every path passed to
  `readFileSync` and `openSync` and require that the linked ADR, and the
  file it points to, are never opened. On Windows without the symlink
  privilege, the second case models a file symlink by mocking `realpathSync`
  and `statSync` (ADR 0073);
- panel-read-findings' 'sends ids matching history after the first poll of a
  shrunken journal fails to open it' makes `openSync` of the journal throw
  ENOENT once.

`journal.Tail` lives in `internal/journal`, which panel tests cannot reach
into. ADR 0274 avoids production seams that exist only for tests, but
`internal/state/lock.go` keeps package variables for exactly this kind of
node:fs mock.

## Decision
- `internal/panel/paths.go` has `var openFile = os.Open`. `readTextCapped`,
  which serves documents, artifacts and reports, and the ADR listing's reads
  go through it. docs_test.go replaces it to record every path opened and
  runs as a non-parallel top-level test. It also requires that a real ADR was
  opened through the seam, so the check cannot pass just because the seam
  sits off the path the listing takes.
- The file-symlink case uses `symlinkOrSkip`, and skips on Windows without
  the privilege. The mocked realpath and stat of ADR 0073 have no Go form.
- `autoEventIndex` counts the entries its tail has handed over, in the `read`
  field. The incremental-read case checks three things: the second poll
  reuses the same index and tail, `read` grows by exactly one, and `seq`
  advances by one.
- The failed-open case first grows the journal past any directory's reported
  size. It then rewrites the journal to the one line through
  `rewriteJournalFailingOpens` and keeps the polls failing for 200 ms of
  20 ms polls:
  - On Windows, it truncates and writes the journal through a `CreateFile`
    handle with share mode 0. Each poll's `os.Open` meanwhile fails with a
    sharing violation, a real failed open of the rewritten, shrunken
    journal. A directory in the journal's place would not do here: Windows
    reports its size as 0 and reading it returns no bytes, so the tail would
    take a clean reset, not a failure.
  - Elsewhere, a directory stands in the journal's place for the hold, which
    makes the poll's read fail. It is then replaced with the file.

  The assertion is the TypeScript's: the stream id and `GET /api/journal`'s
  seq are both 1. The test cannot count the failed polls as the TypeScript
  does.

## Consequences
The assertions keep their intent, and none is weakened to a status-only
check. The `openFile` seam is unexported, and production code never
reassigns it. In the failed-poll case, timing decides how many polls fail.
The failure is a sharing violation (Windows) or a read error (elsewhere),
not ENOENT. Both are failed polls of a shrunken journal, which is what the
finding was about.

## Alternatives considered
- An exported open hook in `internal/journal`: a public mutable variable in
  a production package, for one test.
- Dropping the opened-path and parse-count assertions: this weakens a ported
  test, which the task forbids.
- Timing the second poll against the first: flaky, and it does not show what
  was parsed.
