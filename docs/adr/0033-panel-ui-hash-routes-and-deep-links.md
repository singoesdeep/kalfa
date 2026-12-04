# 0033. The panel UI routes by hash, with fixed deep links for jobs, attempts and documents

- **Status:** accepted
- **Task:** P4
- **Reversal cost:** moderate

## Context
docs/PANEL.md asks for hash routing (`#/run`, `#/commands`, ...) so a reload stays on the
view, and asks the Run view to link "into History" for each attempt and to "the
evidence" for BLOCKED.md — but History and Documents are built by the next task (P5).
The link format is therefore an interface between this task and the next, and between
the Run view and the Commands view (an action on the Run view starts a job and has to
show its console). Nothing in the repository fixed that format.

## Decision
`src/panel/ui/js/lib/routes.js` owns the grammar, as pure functions with tests:

- `#/<view>` selects a view from `VIEWS` (run, commands, history, plan, findings,
  documents, doctor, config). An empty or unknown hash is the Run view.
- `#/<view>/<segment>/...` passes path segments to the view; each segment is
  `encodeURIComponent`-encoded, so a path with `/` is one segment.
- Deep links other views must honour:
  - `#/commands/job/<jobId>` — that job's console (`jobHash`).
  - `#/commands/<commandId>` — that command's form.
  - `#/history/<runId>/<taskId>/<attempt>` — one attempt (`attemptHash`; P5 implements).
  - `#/documents/<root>/<path>` — one operator document, `root` being `repo` or
    `worktree` as `GET /api/docs` lists it (`documentHash`; P5 implements).

A view module exports `render({ api, store, segments, navigate })` returning
`{ el, update?(segments), destroy? }`. When only the segments change on the same view,
the shell calls `update` instead of re-rendering.

## Consequences
P5 can build History and Documents knowing exactly which links already point at them,
and a link copied from the address bar reopens the same place (the token is not in it;
a reload with no token shows the 401 state). Changing a deep link's shape later means
changing `routes.js` and every caller; the helpers keep those callers few. Segments are
strings: a view must validate them against what the API lists, never trust them.

## Alternatives considered
- History API paths (`/run`, `/history/...`): the server serves only files that exist
  under `ui/` and answers 404 for anything else, so a reload would break without a
  server-side fallback route — out of scope for a UI task.
- Query-string state (`#/history?run=...`): more parsing for no gain; ids never
  contain `/` except document paths, which encoding handles.
