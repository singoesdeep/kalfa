# 0044. Refuse job starts with 503 `shutting_down` once panel shutdown begins

- **Status:** accepted
- **Task:** F1.6
- **Reversal cost:** trivial

## Context
Finding 20261204-171053:P3:1: `PanelServer.close()` (`src/panel/server.ts`) keeps the
server listening while it awaits its cleanups, and `JobManager.shutdown()` waits up to
`2 * STDIO_DRAIN_MS` for each piped child. A `POST /api/jobs` whose body finished in that
window spawned a child after the sweep, which nothing then killed. ADR 0029 lists the
job API's refusals but has none for this, so the status and code had to be chosen.

## Decision
`JobManager` has a `closing` flag. `shutdown()` sets it first, synchronously, before it
sweeps any job. `start()` checks it before anything else and throws
`HttpError(503, 'shutting_down', ...)`, so no spawn happens. This adds one refusal to
ADR 0029's `POST /api/jobs` list. Input and cancel requests are not affected.

## Consequences
- No job can start after the sweep, so every job a shutdown must end is one it saw.
- A request that arrives in the window gets a clear JSON error instead of a 201 for a
  job that would be killed or orphaned. The UI shows it like any other refusal.
- Nothing reopens a `JobManager` after shutdown; a panel is closed once.

## Alternatives considered
- Stopping the server from accepting requests before the cleanups: that changes the
  shutdown order for every route and the SSE streams, which is outside this task.
- Starting the job and killing it at once: it still spawns a process during shutdown,
  and an unkillable child would still escape.
- 409: the request does not conflict with a resource's state; the service is going
  away, which is what 503 means.
