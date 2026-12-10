# 0272. Move the journal tail from `internal/cli` to an exported `journal.Tail`

- **Status:** accepted
- **Task:** T13
- **Reversal cost:** moderate

## Context
The panel's journal routes (src/panel/data/journal.ts) read the journal with
the same `JournalTail` that `kalfa status --watch` uses, imported from
src/cli/watch.ts. In Go that tail was an unexported `journalTail` in
`internal/cli`, and `internal/panel` cannot import `internal/cli` (the CLI
will import the panel for `kalfa panel`, and ADR 0271 already keeps the panel
independent of it). The task did not say where the shared reader should live.

## Decision
The tail's reading logic moves, unchanged, to `internal/journal/tail.go` as
`journal.Tail` (`NewTail(path)`, `ReadDetailed() (TailRead, error)`), with
`TailRead{Entries, Malformed, Reset}` and `TailEntry{Ordered, Value, Text}`:
the line in `jsstr.Parse`'s form (key order kept), in encoding/json's form
(for checks and `journal.Describe`), and as `JSON.stringify` text.
`journal.PlainJSON` and the tail's private `decodeUTF8` move with it.
`internal/cli` keeps `journalTail`/`journalTailRead` as a thin wrapper that
converts entries to its `watchEvent`, so `watch.go`'s callers and tests are
unchanged. The one cli test that read the tail's private checkpoint moved to
`internal/journal/tail_test.go` as it was.

## Consequences
The ADR 0094 checkpoint logic exists once, so the panel and `status --watch`
cannot drift apart. `internal/journal` gains a file-reading concern beside the
writer. The cli wrapper copies each read's entries, which is negligible.

## Alternatives considered
A private copy in `internal/panel`, as small helpers like `decodeUTF8` are
copied per package: rejected for 150 lines of offset/checkpoint logic whose
correctness both features depend on. A new `internal/journaltail` package:
no benefit over `internal/journal`, which already owns the journal's format.
