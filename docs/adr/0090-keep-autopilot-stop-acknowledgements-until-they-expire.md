# 0090. Keep autopilot stop acknowledgements readable until they expire

- **Status:** accepted
- **Task:** F1.3
- **Reversal cost:** trivial

## Context
Finding 20261206-001551:C2.6:1. Every `kalfa stop` aimed at the same `kalfa auto` owner writes the same
request file. The owner writes one acknowledgement keyed by its pid and start time. `takeAutoStopAck` in
`src/auto/stop.ts` deleted that acknowledgement on read. A second, concurrent stop then found it missing,
exited 1, and wrongly reported that autopilot released its lock without recording an interruption.

## Decision
The acknowledgement is no longer consumed. `readAutoStopAck` only checks that it exists. To keep the state
directory from filling up, `requestAutoStop` first calls `pruneAutoStopAcks`, which deletes `auto-stopped-*`
files older than `AUTO_STOP_ACK_TTL_MS`. That is 10 times the stop wait window
(`AUTO_STOP_WAIT_ATTEMPTS * AUTO_STOP_POLL_MS`). `stopRun` uses the shared `AUTO_STOP_WAIT_ATTEMPTS`
constant.

## Consequences
Every stop waiting on an owner gets the same answer. Acknowledgement files stay on disk until a later stop
request prunes them. They cannot acknowledge another owner, because each one is keyed by pid and start time.
A stop that polls more than 10 times slower than expected could find its acknowledgement already pruned by
another stop. In that case it reports the non-resumable message.

## Alternatives considered
- A separate request and acknowledgement per stop invocation: this needs a request id protocol between
  `kalfa stop` and the owner, which is more moving parts for the same result.
- Deleting the acknowledgement when the last waiter finishes: this needs waiter reference counting across
  processes, with no reliable way to detect a crashed waiter.
