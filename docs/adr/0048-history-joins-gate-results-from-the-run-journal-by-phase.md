# 0048. History joins each gate group's results by phase, from the attempt record and the run's journal

- **Status:** superseded by 0067
- **Task:** F1.8
- **Reversal cost:** moderate

## Context
Finding 20261204-171053:P5:2. ADR 0035 attached the attempt record's `gates` to the
`gates/` group and showed `landing-gates/` and `setup/` as "Result not recorded". That
was wrong for a reverted landing: `landingFailed` in src/runner/runner.ts records the
landing re-run's results as the attempt's `gates` (`record('gate_failed', { landing:
'reverted', gates })`), so History showed a landing failure as a failure of the lane's
gates. The journal does keep each phase apart: `gates_done` (lane gates, with
`taskId`, `attempt`, durations and paths), `landing_gates` (the re-run, no durations)
and `setup_finished` (per setup command, `index`, and the files it wrote; the task
variant has `taskId` but no `attempt`, the run variant has neither). The run detail
API carries no journal, and the browser's journal is scoped to the displayed run
(ADR 0045), so where the results come from and how they are keyed had to be chosen.

## Decision
This supersedes ADR 0035, whose other rules are restated here unchanged: the attempt
link takes an optional fourth segment, `#/history/<runId>/<taskId>/<attempt>/<file>`,
where `<file>` is an attempt-relative path or a gate folder name, and a missing or
unknown one opens the first artifact; the viewer is chosen in the browser by
`artifactKind(path)` in `js/lib/artifacts.js`; gate files fold into one entry per
folder; the Run view links blocked tasks and protected-path changes as 0035 and 0046
say. Only 0035's gate-results rule ("Result not recorded" for landing and setup) is
replaced:

- History fetches `GET /api/journal?runId=<runId>` once per run, alongside the run
  detail, and caches it as it caches the detail. A failed fetch counts as no events.
- `attemptGateResults(events, taskId, attempt, record)` in `js/lib/artifacts.js` returns
  results by folder: `gates` from `gates_done`, `landing-gates` from `landing_gates`
  (both matched on `taskId` and `attempt`), and `setup` from a task's `setup_finished`
  whose `stdoutPath` or `stderrPath` lies under `artifacts/<safe task>/<attempt>/setup/`,
  named `setup-<index + 1>` as the runner names its files. The last matching event
  wins, because attempt numbers restart on resume (ADR 0046).
- The attempt record's `gates` then take the folder of the phase they belong to, over
  the journal, because they are complete (`landing_gates` carries no `durationMs` and
  no `skipped`): `landing-gates` when `landing === 'reverted'`, `gates` when the record
  names no landing, neither for `landing === 'conflict'` (whose record has no gates).
- A folder with results but no files is still listed as a gate group (finding P5:4).
- The run page shows run-level setup output as a `setup/` gate group with the results of
  the run's `setup_finished` events (those without `taskId`), last per command.
- Each stream in a gate group shows its attempt-relative path, and an artifact link to
  one gate file opens and loads that stream (finding P5:3); evidence links to gate
  files keep the file path instead of the folder.

## Consequences
Lane, landing and setup results each appear under the phase that produced them, and
evidence links reach the cited stream. History now depends on the journal for landing
and setup results, and on the record for the one phase the record holds: a pruned or
unreadable journal leaves the other phases without results. A resumed task whose attempt number repeats shows the latest run
of that number's results next to files that may hold both runs' output (as ADR 0046
already notes for artifacts). The whole run's journal is read per History visit to a
run; a very long journal costs one larger response. A landing that passed has no
record entry for its gates, so its rows show the journal's results, without durations.

## Alternatives considered
- Add per-phase results to the run detail API (server-side join): one request, but a
  read-API change for a UI concern, and the server would duplicate the runner's
  naming rules; rejected as larger than the finding.
- Keep the record only and route it by `landing`: fixes the misattribution but leaves
  lane results unknown whenever the landing was reverted, and setup still unrecorded.
- Use the store's live journal: it holds only the displayed (current) run, so older
  runs in History would have no results.
