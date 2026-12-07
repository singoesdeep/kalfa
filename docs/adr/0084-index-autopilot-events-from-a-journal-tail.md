# 0084. Index the latest autopilot event per chain from a journal tail kept across overview polls

- **Status:** superseded by 0094
- **Task:** C2.5
- **Reversal cost:** trivial

## Context
`GET /api/overview` reports the displayed run's autopilot chain with its
latest `auto_*` journal event (ADR 0061). `autopilotForRun` in
`src/panel/data/auto.ts` found that event by calling `readJournal`, which
reads, parses and describes every line of `.kalfa/journal.jsonl` on every
poll (finding 20261205-232222:A4:2). The panel polls the overview every few
seconds, so each poll's cost grew with the journal's whole history and
blocked the server's single thread while it ran. The finding asked for a
tail reused across polls that resets when the journal is truncated or
replaced; where to keep that state, and how to notice a replaced file,
were left open.

## Decision
`auto.ts` keeps a module-level map from the journal's confined absolute path
to an index: a `JournalTail` (the reader `kalfa status --watch` and the
journal stream use), the file's `dev`/`ino`, a count of valid events read
(`seq`), and per chain id the latest valid `auto_*` event with its `seq`.

On each lookup:
- the journal is `stat`ed; if it is missing or cannot be stat'ed, the index
  for that path is dropped and the result is `null` (as before: no journal,
  no event);
- a different `dev`/`ino` than the index recorded (the file was replaced,
  such as by a rename over it) starts a fresh index;
- the tail reads only appended bytes; when it reports a reset (the file
  shrank), `seq` and the per-chain map are cleared before the new entries
  are counted;
- entries that fail `isJournalEvent` are not counted, so `seq` is the same
  number `GET /api/journal` gives the event (ADR 0040);
- a read that throws leaves the tail's offset where it was and serves what
  the index already holds;
- the description is computed with `describeSafely` only for the one event
  returned.

## Consequences
A poll costs a `stat` plus the bytes appended since the last poll, not the
whole history. The index lives as long as the panel process and holds one
event per chain per journal, so its memory is bounded by the number of
chains. A journal truncated and then rewritten past its old length between
two polls *on the same inode* cannot be told apart from an append: the same
limitation `followJournal` and `kalfa status --watch` already have with
`JournalTail`. Later work that edits the journal in place must therefore
truncate or replace it through a new file, as the existing tools assume.
Tests that build several repositories in one process get separate indexes
because the key is the journal's path.

## Alternatives considered
- **Keep the index on the `PanelContext`** (a WeakMap keyed by the context):
  ties the cache to one server, but tests and callers that pass a fresh
  context object per call would silently lose the cache; the path is the
  identity that actually matters.
- **Read the journal backwards from the end** to find the latest matching
  event: no state to keep, but a chain whose last event is far back (a chain
  that ended long ago, the case the finding names) still scans most of the
  file, and reverse line reading duplicates `JournalTail`'s partial-line
  handling.
- **Cache `readJournal`'s whole result**: would hold every described event in
  memory for one lookup.
