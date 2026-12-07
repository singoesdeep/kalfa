# 0041. The overview reads the active revision only from its run directory, and reports a malformed lock as a problem

- **Status:** superseded by 0071
- **Task:** F1.5
- **Reversal cost:** trivial

## Context
`/api/overview` passed `activePlan.path` from `.kalfa/state.json` straight to `loadRevision`, which resolves any path, absolute or relative, and follows symlinks (finding 20261204-171053:P2:2). A missing revision came back as a problem, but ADR 0030 says a missing file is `null`. The overview's lock field used `readLock`, which treats corrupt JSON as no lock, so a malformed lock and an absent lock produced the same `null` (P2:3). Neither the spec nor ADR 0030 says what to answer when the state names a revision outside the run directory.

## Decision
- `revisionFile` in `src/panel/data.ts` first requires `resolve(cwd, path)` to be directly inside `<stateDir>/runs/<runId>/` and named `plan.rev-<n>.json`, as `writeRevision` names it. If that file does not exist, the plan field is `null`; there is no fallback to `kalfa.plan.json`, as with `kalfa status`. If it exists, the run id must be a directory under `<stateDir>/runs/` and the file must pass `confine`, so it lies inside the run directory after `realpath` and is a regular file. Only then is it passed to `loadRevision`, whose parse or validation error becomes the field's problem. A path that fails any other check is the problem "the run's active plan <path> is not a plan revision in <stateDir>/runs/<runId>/" and is never opened.
- `readLockStrict` in `src/state/lock.ts` returns `undefined` when there is no lock file. It returns the lock when the file is a JSON object with a finite numeric `pid` and string `runId` and `startedAt`, and otherwise throws `MalformedLockError`, whose message is fixed so that no lock contents leak. The overview's `lock` is `{ pid, startedAt }`, `null`, or `{ problem }`. `readLock`, `isRunLive` and lock acquisition are unchanged, so liveness still treats a corrupt lock as no lock.

## Consequences
- A state file edited by hand to follow a plan elsewhere is visible as a problem in the panel. The resume path in `runner.ts` and `kalfa status` still use `loadRevision` unconfined; the panel is stricter than the CLI here.
- The UI reads `overview.lock?.pid`, so a problem shows as no pid; it does not yet display the lock problem.
- A run whose directory was deleted while its state survives gets `plan: null`, since its revision is missing.
- A malformed revision's problem names the revision by its real absolute path, because the confined path is what `loadRevision` is given.

## Alternatives considered
- Answering `null` for a revision outside the run directory. Rejected because it hides that the state points somewhere it should not.
- Confining `loadRevision` itself. Rejected as out of scope: the runner's resume path and `kalfa status` depend on it, and the finding is about what the panel serves.
- Validating the lock's shape in the panel rather than in `lock.ts`. Rejected because the finding asks for a strict read mode next to `readLock`, where other callers can reuse it.
