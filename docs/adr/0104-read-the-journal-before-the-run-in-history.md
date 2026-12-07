# 0104. Read the run's journal before its state in History, and cache the pair as one snapshot

- **Status:** superseded by 0110
- **Task:** F2.7
- **Reversal cost:** trivial

## Context
History (`src/panel/ui/js/views/history.js`) fetched the run detail
(`/api/runs/:id`, which carries the attempt records) and the journal
(`/api/journal`) concurrently with `Promise.all`, each cached on its own.
The run could be read just before the runner saved a resumed execution's
record and the journal just after it journalled the completion, so ADR
0095's settlement check accepted the previous execution's record and showed
its landing failure beside the successful execution (finding
20261206-153903:F1.7:2). A failed journal read was also dropped from its
cache alone, so the next attempt page paired a newer journal with the
cached older run. Neither endpoint exposes a version to compare.

## Decision
`loadSnapshot(runId)` replaces `loadRun` and `loadEvents`. It reads the
journal first and requests the run only after the journal response
arrived, and caches the two together as one promise per run. The runner
saves the state file (`RunStore.addAttempt` → `flush`, a synchronous
write and rename) before it journals the event that settles the attempt
(ADR 0103, carrying forward 0095, lists them), so every record a settlement in the journal vouches
for is already on disk when the run is read. A journal that cannot be read
yields no events, as before (ADR 0048), and the snapshot is then not kept,
so the next draw reads both again. A failed run read drops the snapshot.

## Consequences
The run's page and attempt pages take two sequential requests instead of
two parallel ones. The run may be newer than the journal (a record saved
whose settlement was not yet journalled); 0103 then withholds the record's
gates, which is the safe direction. This relies on the runner keeping the
order "save the record, then journal the settlement", and on the panel's
endpoints reading the files on each request.

## Alternatives considered
- **A combined server endpoint returning both:** the server reads the
  two files one after another too, so it needs the same ordering, and it
  adds an API for one view.
- **Version stamps on records and events:** changes the state schema and
  the writer; rejected for the reason ADR 0069 and 0095 give.
- **Retry until the two reads agree:** there is no field to compare them
  by.
