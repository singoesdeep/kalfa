# 0034. The run indicator, task phase and Run actions are derived in the browser from the overview and the journal

- **Status:** accepted
- **Task:** P4
- **Reversal cost:** moderate

## Context
The shell needs a run indicator (no run / live / finished / needs you / died), the board
needs each running task's phase, and the Run view's Start, Resume, Stop and Dry run must
map onto catalog commands. P2's API serves the raw facts (`/api/overview`, the journal
and its stream) and no derived states; P3's catalog has no "resume" command. The page
must also stay within the browser's per-host connection limit while several views want
live data.

## Decision
- **One store** (`js/store.js`) owned by the shell polls `GET /api/overview` every 3 s,
  holds the current run's journal (`GET /api/journal`, then one `GET /api/journal/stream`
  EventSource; events merged by `seq`, and `?after=<last seq>` fetched again after a
  reconnect), and refreshes `GET /api/docs` every fifth poll or when the run changes.
  Views subscribe; at most one journal stream and one job stream are open at once.
- **Derivations** live in `js/lib/board.js`, pure and tested:
  - run state: no `run` → none; `run` is `{problem}` → problem; `live` → live; no
    `finishedAt` and not live → died; finished with a blocked task, a task with
    `protectedPaths`, or `stoppedEarly` → needs-you; otherwise finished.
  - a task recorded `running` while the run is not live is shown as interrupted.
  - phase: the last `phase` event (or event carrying `phase`) for the task since its
    `task_start`/`attempt_start`, cleared by `task_done`, `task_blocked`,
    `task_skipped`, `task_interrupted`, `task_landed`, `lane_failed`; `Phase` values are
    grouped into Builder, Gates, Review, Landing (and Wrapping up for stash/blocked).
- **Actions** are catalog jobs: Start → `run` (with `new: true` when an unfinished run
  exists, because bare `kalfa run` refuses then); Resume → `run` with `runId` of the
  current run; Stop → `stop`; Dry run → `run` with `dryRun: true`. Start, Resume and Stop
  go through the confirmation dialog and send `confirm: true`; Start and Resume state the
  configured `policy.max_*_cost_usd` ceilings read from `GET /api/config`, or say none is
  set or that kalfa.yaml could not be read. After starting, the page opens the job's
  console (`#/commands/job/<id>`).

## Consequences
No server change was needed, and the derivations are unit-tested without a browser. The
rules now exist in two places — here and in `kalfa status` (`src/cli/status.ts`) — so a
change to what "needs you" means must be made in both. The indicator lags a state change
by up to one poll (3 s). A second browser tab opens its own stream and poll.

## Alternatives considered
- A server-side `/api/status` returning derived states: cleaner single source, but it
  changes P2's API surface from a UI task, against the "do what the section says" rule.
- Polling the journal instead of streaming: simpler, but the feed would lag and the API
  already offers the stream.
