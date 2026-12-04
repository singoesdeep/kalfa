# 0030. Panel read-API fields are the value, `null`, or `{ problem }`; a run's state and goal come from where Kalfa already keeps them

- **Status:** accepted
- **Task:** P2
- **Reversal cost:** moderate

## Context
docs/PANEL.md P2 says a missing file answers 200 with the field `null` and an unparseable file is reported as `{ problem: "<message>" }` "for that field", but it does not fix the response shapes, and several routes need data that is not where the table implies:

- `RunRecord` has no `goal`; only the plan and the `run_start` journal event carry it.
- A run's state is in `.kalfa/state.json` while the run is current, and in `.kalfa/runs/<id>/state.json` only once a later run replaced it (ADR 0014).
- The current run's `planPath` is absolute and machine-specific (the fixture's names `C:\work\tohum\...`).
- The doctor route must not depend on claude or codex being installed in tests, and `PanelContext` has no probe seam.

## Decision
- Every field read from a file is `T | null | { problem: string }` (`src/panel/data/field.ts`). A route never answers 5xx for a file it could not read. Values derived from a field that did not load (`order`, `blastRadius`, `waves` on `/api/plan`) are `null`.
- A run's state is read from `.kalfa/state.json` when its `runId` matches, else from `.kalfa/runs/<id>/state.json`, else `null`. `readStateFile` is called directly, not `readAncestorState`, which swallows the error that `problem` needs.
- A run's goal is taken from its latest `run_start` journal event, else `null`.
- The overview's plan follows `kalfa status`: the run's `activePlan` revision when it has one, else `kalfa.plan.json` in the panel's cwd. `/api/plan` always reads `kalfa.plan.json`. `planPath` from the record is never used.
- The lock is served as `{ pid, startedAt }` only.
- `data.ts` exports `createDataRoutes(ctx, deps)` with seams (`probe`, `isAlive`, `pollMs`, `keepAliveMs`); `routes(ctx)` calls it with the defaults. Tests inject through the server's existing `routes` option, so `server.ts`, `app.ts` and `PanelContext` are unchanged.
- "ADRs" in `/api/docs`, for the repository and the worktree alike, means the numbered records `readAdrs` recognises (`NNNN-*.md`). The generated `docs/adr/README.md` index is not listed or served, since it is derived from the records. A document is listed only when it is a regular file at its listed path; symlinks are refused even when they point inside the root.
- Artifact paths are relative to the run directory (`artifacts/<task>/<n>/...`, `setup/...`), `/`-separated. Artifacts and documents are returned as JSON `{ text, size, truncated }`, so the truncation flag travels with the text. Each gets a `kind` from a fixed set (`diff`, `markdown`, `jsonl`, `findings`, `decision`, `gate`, `json`, `text`).

## Consequences
- The UI (P4, P5) can treat every file-backed field the same way: value, empty state, or problem banner.
- A run that never wrote `run_start` to this repository's journal has a `null` goal. So does a run whose journal was deleted.
- Liveness and the doctor probe are not seams on `PanelContext`. Another module that needs them must take its own deps parameter or add them to the context.
- Serving artifacts as JSON instead of raw text means a large artifact is held in memory twice while it is encoded. The 2 MB cap bounds this.

## Alternatives considered
- Answering 422 or 500 for an unreadable file. Rejected because the spec forbids it, and one bad file would blank the whole view.
- Reading the goal from the plan file. Rejected because the plan file shows what is checked out now, not what an old run followed.
- Adding `probe` and `isAlive` to `PanelContext`. Rejected because it needs edits to `server.ts` and `route.ts`, which another task is working near.
- Serving artifacts as `text/plain` with headers for the size and the truncation flag. Rejected because JSON keeps one error format and one client path.
