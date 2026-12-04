# 0025. Panel routes are data; the server owns every cross-cutting rule

- **Status:** accepted
- **Task:** P1
- **Reversal cost:** moderate

## Context
docs/PANEL.md fixes that a route module exports `routes(ctx: PanelContext): Route[]` and that
`PanelContext` carries at least `cwd`, `stateDir` and the spawner and clock seams, but leaves the
shape of `Route`, how a route answers (JSON, text, server-sent events), how errors with a status
are raised, how path parameters are written, and what an empty POST body means. P2 and P3 run in
parallel and may edit only `data.ts` and `jobs.ts`, so this contract has to be complete now.

## Decision
`src/panel/route.ts` defines the contract:

- `Route = { method: 'GET' | 'POST'; path; stream?; handle(req) }`. `path` segments starting with
  `:` match one non-empty segment and arrive percent-decoded in `req.params`.
- `req` carries `params`, `query` (`URLSearchParams`), `body` (parsed JSON for POST, `undefined`
  when the body is empty), `headers`, and an `AbortSignal` aborted on client disconnect or server close.
- A handler returns `json(body, status)`, `text(body, status, contentType)` or `sse(start)`;
  `start` receives an `SseStream` (`send`, `comment`, `keepAlive`, `onClose`, `close`).
- A handler throws `HttpError(status, code, message)` for a non-2xx answer; anything else thrown
  is a 500. Both become `{ "error": { "code", "message" } }`.
- `PanelContext = { cwd, stateDir, version, spawner, clock, cli, onClose }`. `stateDir` is the
  directory name relative to `cwd` (`.kalfa`), as `ensureStateDir(cwd, stateDir)` takes it.
  `cli` is `{ execPath, execArgv, entry }` for re-spawning the running CLI (P3). `onClose(fn)`
  registers cleanup that `server.close()` awaits.

The server (`server.ts`) applies, in this order and for every request: security headers and
`Cache-Control: no-store`; Host check (403); Origin check (403); for `/api/*` the token (401; `?token=`
accepted only when a route matching the path has `stream: true`); 404 for an unknown path, 405 for a
wrong method; for POST, `content-type: application/json` (415), body limit 1 MB (413, read to the end
so the client gets the answer rather than a reset) and JSON parse (400). Unknown `/api` paths without
a token are 401, not 404, so the route table is not probeable.

## Consequences
Route modules contain no security code and cannot forget it. A route that needs another method
(PUT, DELETE) or a non-JSON body needs `route.ts` and `server.ts` changed. Every POST must send a JSON
content type, even one with no body (P3's `cancel`). Static files are served only for `.html .css .js
.svg .json`; any other file in `ui/` is 404 and needs an entry in `CONTENT_TYPES`.

## Alternatives considered
Handlers writing directly to `ServerResponse` (as plain node:http): most flexible, but each route
module would have to repeat headers and error formatting, and P2/P3 could diverge. A per-route
middleware list: more machinery than three modules need.
