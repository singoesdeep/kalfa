# 0042. A named journal run id must be a run directory, and the stream renumbers when the journal shrinks

- **Status:** accepted
- **Task:** F1.5
- **Reversal cost:** trivial

Supersedes [0031](./0031-journal-events-are-numbered-by-position-and-streamed-by-polling.md).

## Context
ADR 0031 let a `runId` filter name "the current run or a directory under `.kalfa/runs/`". docs/PANEL.md P2 says a run id "must match an existing directory name under `.kalfa/runs/`". When the current state outlived its run directory, both journal endpoints therefore accepted an id the spec requires them to reject (finding 20261204-171053:P2:7). ADR 0031 also accepted that a rewritten journal renumbers `seq`, but the stream kept counting from its old position after `JournalTail` restarted the file, so its ids no longer matched `/api/journal` (P2:5).

## Decision
This restates 0031 with two changes.

- Each event's `seq` is its 1-based position among the valid events of `.kalfa/journal.jsonl` (ADR 0040), read by `JournalTail`. `after=n` returns events with `seq > n`. The stream sends each event as `event: journal`, with `id: <seq>` and data `{ seq, event, description }`.
- **Changed:** a `runId` the client names, on `/api/journal` and on `/api/journal/stream`, must be the name of a directory under `.kalfa/runs/` (`requireRunId`), or the route answers 404. Being the current run is no longer enough.
- With no `runId`, `/api/journal` returns the current run's events. When there is no readable current run, it returns every event with `runId: null`. The stream without `runId` sends every event.
- The stream sends only events appended after the client connected. It polls `JournalTail`'s byte offset with an unref'd `setInterval` (500 ms), sends a 15 s keep-alive, and clears both timers in `stream.onClose`.
- **Changed:** when `JournalTail.readDetailed()` reports `reset` (the file shrank), the stream sets its counter back to zero before numbering that read's events, so its ids stay equal to the `seq` that `/api/journal` gives the same events.

## Consequences
- A run whose directory is gone cannot be filtered by id, even while it is current. Its events remain reachable through the default (no `runId`).
- A shrink followed by growth past the old offset between two polls is not detected as a reset, as with `kalfa status --watch`. Ids can then disagree until the next shrink. An append-only journal does not do this.
- Everything else 0031 accepted still holds: an event landing between the history fetch and the stream connect is missed unless the client re-fetches with `after`, and polling adds up to 500 ms latency.

## Alternatives considered
- Keeping the current-run exception and changing the spec. Rejected: the spec is explicit, and the default already covers the current run.
- Restarting the stream (closing it) on a shrink, so the client reconnects and re-fetches. Rejected because it adds a reconnect protocol for a rare event. Renumbering in place keeps one rule: ids are `seq`.
