# 0045. Scope the browser's journal stream and catch-up to the displayed run, and resume catch-up from the last confirmed cursor

- **Status:** superseded by 0068
- **Task:** F1.7
- **Reversal cost:** trivial

## Context
Finding 20261204-171053:P4:1. ADR 0034's store bullet says the store opens one
`GET /api/journal/stream` EventSource and, after a reconnect, fetches
`?after=<last seq>`. The stream was opened without `runId`, so `followJournal`
(src/panel/data/journal.ts) sent every run's events, and "last seq" was the highest
seq the browser held — which a stream event delivered during a reconnect could
advance past a gap. The Run view's feed then filtered on `seq > feedSeq`, so events a
late catch-up recovered were merged into the store but never shown. ADR 0034 does not
say which run the stream follows or what "last seq" means when the stream and the
catch-up race; this record settles both. It refines that one bullet of 0034, whose
derivations and actions still stand, so 0034 is not marked superseded.

## Decision
- `js/store.js` opens the stream as `/api/journal/stream?runId=<current run>` and asks
  catch-up for `/api/journal?after=<cursor>&runId=<current run>`. With no current run
  it opens them unscoped, as before. When the overview names a different run, the old
  stream is closed and a new one opened for the new run; stream events and catch-up
  responses that arrive for a run no longer displayed are dropped.
- `cursor` is the highest seq a catch-up *response* returned (or the `after` it asked
  for). Stream events never move it. A reconnect's catch-up starts from it, so a gap is
  always re-requested; the overlap is harmless because events merge by `seq`.
- The Run view's feed keeps a map of the seqs it shows and inserts each newly described
  event before the first shown event with a higher seq, instead of filtering on the
  highest seq seen.

## Consequences
The feed is in seq order whatever order events arrive in, and never shows another
run's events. A reconnect may re-download events already held since the last catch-up
(bounded by one connection's worth of events). A run switch reopens the stream, so
there is a short window with no stream; the new stream's `open` catch-up covers it.
The stream URL now carries a run id, so the server's ADR 0042 check (a named run id
must be a run directory) applies: the id always comes from the overview's current run.

## Alternatives considered
- Advance the cursor on contiguous stream events too: fewer re-downloads, but more
  state to get wrong for a small saving.
- Rebuild the whole feed from `state.events` on every change: simplest ordering, but
  it would reset the operator's scroll position and the sticky "Jump to latest" state.
