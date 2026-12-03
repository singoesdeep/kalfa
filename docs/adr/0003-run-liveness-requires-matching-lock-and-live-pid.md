# 0003. A run is live only when the lock names that run and its pid is alive

- **Status:** accepted
- **Task:** K3b
- **Reversal cost:** trivial

## Context
W2 says `status` should "read the lock and check its pid", and add `"live": boolean` to
`--json`. It does not cover a lock held by a different run, a missing lock, or what `live`
means for a finished run. `status --watch` already had a private rule for this: the lock
must exist, match the run id, and hold a live pid. (This record carries over the decision
from the abandoned K3 work, which never landed.)

## Decision
`isRunLive(cwd, runId, {stateDir, isAlive})` in `src/state/lock.ts` is that rule, made
public with an injectable `isAlive`. It is shared by `kalfa status` (now in
`src/cli/status.ts`, `showStatus`/`renderStatus`) and `status --watch`
(`src/cli/watch.ts`, new `WatchOptions.isAlive`).

`status` computes `live = !finishedAt && isRunLive(...)`:
- A finished run is never live, and the pid is not checked.
- An unfinished run that is not live is shown as `interrupted` in the header. Its
  `running` tasks are shown as `interrupted` on the board, listed on an
  `interrupted: R1, R5` line, and the resume command is printed. The
  `kalfa status --watch` hint is printed only for a live run.
- `--json` prints the record with `live` added next to its other fields. Nothing is
  written back to state or to the lock.

The `status --watch` exit codes are unchanged.

## Consequences
If the lock was taken over by another run (`--force`), this run reads as interrupted even
though a process is alive, which is correct for this run. `live` is a derived field that
appears only in `--json` output; it is never stored in `state.json`, so the schema is
unchanged. A consumer of `status --json` that compared the output to `state.json`
verbatim now sees one extra key. A pid reused by an unrelated process after a crash
makes a dead run look live; W2's `kalfa stop` (K3c) is where that matters more.

## Alternatives considered
Treating any live pid in the lock as live, whatever run it names: a different run holding
the lock would then make this one look "in progress" when it is not. Writing `live` into
state: it goes stale the moment the process dies, which is the exact failure being fixed.
