# 0037. Reject finding 20261204-171053:P6:1: the README's panel views and read API are shipped, so they stay described as present

- **Status:** accepted
- **Task:** F1.1
- **Reversal cost:** trivial

## Context
Finding `20261204-171053:P6:1` says the README's "The panel" section
describes browser features absent from the checkout: that the page only calls
`/api/ping`, never uses the command and job APIs, and that
`src/panel/data.ts` registers no routes. It asks for the view list to be
relabelled as planned.

The review looked at P6's checkout. In that run P6 landed before the panel
interface tasks P4 and P5 (`git log`: `c859c8a kalfa: landed P6`, then
`b8d1cd1 kalfa: landed P4`, `e92ab48 kalfa: landed P5`). The current tree is
what an operator gets, and that is what this record checks.

## Decision
Reject the finding and leave the README's view list and its
"run any command, watch its output, follow a live run" description as is.
The code it describes is present:

- `src/panel/app.ts` `buildRoutes` returns
  `[...coreRoutes(ctx), ...dataRoutes(ctx), ...jobRoutes(ctx)]`, and
  `src/panel/server.ts` uses `buildRoutes` by default.
- `src/panel/data.ts` `createDataRoutes` registers the read API: `GET`
  `/api/overview`, `/api/plan`, `/api/config`, `/api/doctor`,
  `/api/contract`, `/api/runs`, `/api/runs/:runId`,
  `/api/runs/:runId/artifact`, `/api/journal`, `/api/journal/stream`,
  `/api/findings`, `/api/docs` and `/api/docs/file`, exercised by
  `tests/panel-data.test.ts` and `tests/panel-journal-stream.test.ts`.
- `src/panel/ui/index.html` loads `/js/main.js`, which imports and routes the
  eight views the README lists: `views/run.js`, `commands.js`, `history.js`,
  `plan.js`, `findings.js`, `documents.js`, `doctor.js` and `config.js`.
  `tests/panel-ui-views.test.ts` exercises History, Plan, Findings,
  Documents, Doctor and Config.
- `src/panel/ui/js/views/commands.js` drives the job API: it reads
  `GET /api/commands`, starts jobs with `POST /api/jobs`, streams
  `/api/jobs/:id/stream`, and posts `cancel` and `input`.

No README change and no regression test go with this record: there is no
defect on the current code path to fail a test.

## Consequences
The README keeps describing the panel as a working front end. If a view or
the read API is ever removed, the README has to change with it; nothing here
adds a test tying each listed view to a module, so that drift would again
rest on review.

## Alternatives considered
- Relabel the views as planned, as the finding suggests: that would make the
  README wrong about the shipped code and send operators away from views
  that work.
- Add a test asserting each README view name has a module under
  `src/panel/ui/js/views/`: useful, but it guards against a future drift
  rather than fixing a present one, so it is out of scope for a rejection.
