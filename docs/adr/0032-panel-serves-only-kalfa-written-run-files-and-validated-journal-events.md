# 0032. The panel serves only Kalfa-written run files and only validated journal events

- **Status:** superseded by 0037
- **Task:** P2
- **Reversal cost:** trivial

## Context
docs/PANEL.md P2 says the artifact route serves "one artifact file" and that the panel "never serves `.env` ... or arbitrary repository files", but does not say which files of `.kalfa/runs/<id>/` count as artifacts. A containment check alone (realpath inside the run directory) let the route serve any regular file there, including a `.env` or a file an agent dropped in, and the run listing advertised them.

The journal is append-only JSONL that `JournalTail` parses with `JSON.parse` and casts to `JournalEvent` without checking the shape. `describe` trusts each event type's optional fields (`results` is an array, `over` is a list), so one malformed line could throw out of a request handler (a 500 on `/api/journal`, `/api/runs`, run detail) or out of the stream's poll timer (taking the process down).

## Decision
- `isServableArtifact(rel)` in `src/panel/data/runs.ts` is the one allow-list, used for both the run-detail listing and the artifact route: `artifacts/<task>/<digits>/<file...>` (written by `ArtifactStore`), `setup/<name>.log` (`ArtifactStore.runSink`), and `plan.rev-<n>.json|md` at the run root (plan revisions). Any segment starting with `.` is refused at every depth. The route checks the path as requested, confines it with `realpath`, then checks the canonical path relative to the real run directory again, so a symlink inside `artifacts/` that points at the run's `.env` or `state.json` is a 404. The run's `state.json` is not served as a file; the runs routes already serve what it says.
- `isJournalEvent` in `src/panel/data/journal.ts` validates each entry: a non-array object with string `at`, `runId`, `type`, and optional string `taskId`, finite-number `attempt`, string `phase`. Entries that fail are not numbered, filtered or described. They are counted and reported as `problem: "N journal entries are not a valid event and were skipped"` on `/api/journal`, and as an `event: problem` frame on the stream. `describe` is called through `describeSafely`, which turns a throw into `description: null`. The stream's poll body is wrapped so nothing escapes the timer.

## Consequences
- A new kind of run-level file Kalfa starts writing is invisible to the panel until it is added to the allow-list.
- `seq` counts valid events only. A malformed line that is later repaired renumbers what follows, as ADR 0031 already accepts for unparseable lines.
- An event that is valid at the top but odd inside is still served, with no description; the UI has to handle `description: null`, which it already must.
- Lines that are not JSON at all are still dropped silently by `JournalTail` and are not counted in the problem; counting them would mean re-implementing the tail.

## Alternatives considered
- A deny-list (`.env*`, `state.json`) on top of containment: rejected, because anything not foreseen would still be served.
- Fixing `describe` in `src/cli/watch.ts` to be defensive: out of scope for P2 and it would still leave invalid top-level shapes reaching the filters; the panel validates at its own boundary instead.
- Turning a malformed journal into a whole-field `problem` with no events: rejected, because one bad line would hide every good event after it.
