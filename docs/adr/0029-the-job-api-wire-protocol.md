# 0029. The job API's wire protocol: `{ job }` envelopes, `output`/`truncated`/`exit` SSE events, and `GET /api/commands`

- **Status:** accepted
- **Task:** P3
- **Reversal cost:** moderate

## Context
docs/PANEL.md (P3) names the job routes but not their payloads, the SSE event names, or
how the UI (P4, written in a later session) gets the catalog it must render "from the
catalog". P4 builds directly on whatever P3 sends.

## Decision
All in `src/panel/jobs.ts`; errors use the server's `{ error: { code, message } }`.
- `GET /api/commands` -> `{ commands: CATALOG, excluded: EXCLUDED }` (from `commands.ts`).
- `POST /api/jobs { command, values?, confirm? }` -> 201 `{ job }` (a `JobView` without
  output). Refusals: 400 `bad_request` / `unknown_command` / `unknown_option` /
  `invalid_value`; 409 `confirmation_required` (dangerous, `confirm !== true`);
  409 `job_active` (message names the active job's id and command line). If the spawn
  itself fails the answer is still 201, with the job already `status: 'failed'` and `error` set.
- `GET /api/jobs` -> `{ jobs }` (oldest first, no output); `GET /api/jobs/:id` ->
  `{ job }` with `output: [{ seq, stream: 'stdout'|'stderr'|'stdin', text }]`.
- `POST /api/jobs/:id/input { text }` -> `{ ok: true }`; `POST /api/jobs/:id/cancel` ->
  `{ job }`; 409 `not_running` for a finished job, 409 `no_input` for a job without stdin.
- `GET /api/jobs/:id/stream?token=` sends, in order: `truncated` `{ droppedChunks,
  droppedBytes }` if output was already dropped; one `output` event per kept chunk (SSE
  `id` = `seq`); live `output` events; finally `exit` carrying the final `JobView`, after
  which the server closes the stream. `Last-Event-ID` is ignored.
- `JobView` fields: `id` (a decimal counter, per panel process), `command`, `argv`, `status`
  (`running|exited|cancelled|failed`), `startedAt`/`endedAt` (ISO), `exitCode`, `signal`,
  `cancelled`, `error`, `pid`, `logPath`, `detached`, `acceptsInput`, `truncated`,
  `droppedChunks`, `droppedBytes`.

## Consequences
- The UI renders forms purely from `/api/commands` and needs no per-command code.
- A reconnecting `EventSource` gets a full replay again: the UI must close it on `exit`
  (or it reconnects to a finished job and replays once more) and dedupe by `seq`.
- Job ids restart at 1 with every panel process; they are not stable across restarts.

## Alternatives considered
- Honouring `Last-Event-ID` to resume from a `seq`: more server code for a case (a
  dropped loopback connection) that a dedupe by `seq` in the client already covers.
- Putting the catalog in a static JSON file under `ui/`: it would duplicate `commands.ts`
  and drift from it; the catalog test guards only the TypeScript.
