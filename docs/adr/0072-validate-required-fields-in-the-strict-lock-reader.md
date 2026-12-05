# 0072. Validate required fields in the strict lock reader

- **Status:** accepted
- **Task:** P1.8
- **Reversal cost:** trivial

## Context
ADR 0041 defined a valid lock for overview reporting as a JSON object with a finite numeric PID and string run ID and start time. Finding `20261205-001619:F1.5:3` showed that this admits records that lack the required `LockInfo.command` string and PIDs that `isProcessAlive` rejects.

## Decision
This record supersedes ADR 0041 and carries forward its active-revision rules and lock response shapes. The strict reader requires a positive integer PID and string `runId`, `startedAt`, and `command` fields. Existing malformed records produce the fixed `MalformedLockError` message, and an absent lock produces `null` in overview. Liveness and acquisition continue to use `readLock`.

## Consequences
Overview reports incomplete lock records as a problem and keeps the command private. A matching live PID can still give `live: true` alongside a lock problem if the command is missing or has the wrong type, because liveness still depends on the run ID and PID.

## Alternatives considered
Validating only the fields displayed in overview would permit the strict reader to return an incomplete `LockInfo`. Reusing the strict reader for liveness could report a still-running process as interrupted solely because its command field was malformed.
