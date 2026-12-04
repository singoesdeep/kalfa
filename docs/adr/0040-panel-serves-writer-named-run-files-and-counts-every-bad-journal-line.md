# 0040. The panel serves only run files named as Kalfa's writers name them, and counts every bad journal line

- **Status:** accepted
- **Task:** F1.5
- **Reversal cost:** trivial

Supersedes [0032](./0032-panel-serves-only-kalfa-written-run-files-and-validated-journal-events.md).

## Context
ADR 0032 allowed any non-dot file under `artifacts/<task>/<n>/`, refused a dot-prefixed segment at every depth, and accepted that `JournalTail` drops non-JSON lines silently. Review of run 20261204-171053 found three consequences of that:

- A stray file an agent or a person dropped into an attempt directory was listed and served although no writer produced (or redacted) it (finding P2:1).
- `TaskSchema` accepts task ids that start with a dot and `ArtifactStore`'s `safe` keeps a single leading dot, so the blanket dot ban hid that task's genuine evidence (P2:8).
- `/api/journal` answered `problem: null` for a journal with lines that are not JSON (P2:4), and the stream kept its old numbering after `JournalTail` restarted a shrunken file at byte zero, so stream ids stopped matching `seq` (P2:5).

## Decision
`isServableArtifact(rel)` in `src/panel/data/runs.ts` remains the single allow-list for the run-detail listing, the requested path, and the canonical path after `realpath`. It now accepts only:

- `artifacts/<task>/<digits>/<file>`. `<task>` is any name `safe` (now exported from `src/state/artifacts.ts`) leaves unchanged, except `.`; a leading dot is allowed. `<file>` is one of `builder.{stdout.log,stderr.log,tools.jsonl,prompt.md,report.md}`, `review[.second].{stdout.log,stderr.log,raw.txt,findings.json,request.json}`, `diff.patch`, `diff.stat.txt`, `decision.json` or `landing.conflict.txt`, or `{gates,landing-gates,setup}/.../<name>.{stdout,stderr}.log`. Below the task directory no segment may start with a dot, and each must be unchanged by `safe`.
- `setup/<name>.log` and `plan.rev-<n>.{json,md}` at the run root, unchanged from 0032, with the dot ban on every segment.

`JournalTail` (`src/cli/watch.ts`) gains `readDetailed()`, returning `{ entries, malformed, reset }`. `malformed` counts complete, non-blank lines that are not JSON. An unfinished last line is still held back and is not counted. `reset` is true whenever the read found the file shorter than its offset, even when that read returns nothing. `read()` returns `readDetailed().entries`, so `kalfa status --watch` is unchanged. The panel folds `malformed` into the existing invalid count, so one message ("N journal entries are not a valid event and were skipped") covers both kinds. `followJournal` sets its counter to zero on `reset`, so the ids it sends after a shrink are the `seq` that `GET /api/journal` gives the same events.

Kept as 0032 decided them:

- `isJournalEvent` in `src/panel/data/journal.ts` validates each JSON entry: a non-array object with string `at`, `runId` and `type`, plus optional string `taskId`, finite-number `attempt` and string `phase`. Entries that fail are not numbered, filtered or described; they are counted with the malformed lines.
- `describe` is called through `describeSafely`, which turns a throw into `description: null`.
- The stream's poll body is wrapped so nothing escapes the timer, and a problem found by a poll is sent as an `event: problem` frame.
- The run's `state.json` is never served as a file, and the route checks the path as requested, confines it with `realpath`, then checks the canonical path relative to the real run directory again.

## Consequences
- Every new artifact name a writer adds is invisible to the panel until it is added to `ATTEMPT_FILE` or the folder rule in `runs.ts`. That is the price of not serving strays.
- A gate whose name starts with a dot writes `gates/.name.stdout.log`, which is refused. Gate names are free text in `kalfa.yaml`, and a leading dot is rare enough that keeping the dot ban below the task directory was preferred.
- A stray file that happens to use a writer's name and layout is still served. The allow-list checks names, not provenance.
- After a shrink the stream re-sends the rewritten file's events from `seq` 1. A client that remembers the last id has to treat a lower id as a restart; the current UI does not deduplicate journal events by `seq`, so it is unaffected.

## Alternatives considered
- Keeping 0032's rule and adding a provenance manifest written by `ArtifactStore`. Rejected: it needs a writer-side change and migration for existing runs, for little gain over name matching.
- Reading the attempt's `decision.json` evidence list as the allow-list. Rejected because sinks (builder and gate logs) are not always cited there, and a crashed attempt has no `decision.json`.
- Re-implementing the tail in the panel to count bad lines. Rejected because two tails would drift. The shared tail reports what it skipped instead.
