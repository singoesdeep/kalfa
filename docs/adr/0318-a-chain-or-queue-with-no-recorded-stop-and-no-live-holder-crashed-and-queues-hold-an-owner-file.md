# 0318. A chain or queue with no recorded stop and no live holder has crashed, and a running queue holds an owner file to say it is live

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context
docs/HANDOFF.md H3 asks `kalfa status` and the panel to report a chain or queue as crashed when its state is not
ended while no live process holds its lock (a dead pid, or no lock). Three things were left open.

- **What "its lock" is.** A chain has the run lock (`.kalfa/run.lock`), but autopilot takes it under a throwaway run
  id and only renames it (`SetRunID`) to the round it is about to run. The lock never names the chain id. A queue has
  no lock of its own. `queue.lock` is only held for the length of one file edit. `run.lock` exists only while one of
  the queue's chains runs, so a live queue that is planning a goal, or between goals, holds nothing. Under "no lock
  means crashed" every planning queue would read as crashed, and `--if-needed` (ADR 0319) would start a second queue
  process on top of it.
- **Whether a recorded stop counts.** A chain with `lastStop` set (`interrupted`, `provider_unavailable`) and a queue
  with `lastStop` set stopped cleanly. They are also "not ended with no live holder".
- **How it is shown.** `status --json` and the panel's views are compared field by field in tests and goldens.

## Decision
- `internal/state/crash.go` holds the single rule as `ChainCondition` and `QueueCondition`. They return `ended`, then
  `stopped` (a `lastStop`, or an older version's `endReason: provider_unavailable`, ADR 0316), then `running` when a
  live holder exists, and otherwise `crashed`. `kalfa status`, the panel and `--if-needed` all call these functions.
  Each takes an injectable `IsAlive`.
- **Chain holder** (`ChainHolder`): the run lock, when its pid is alive and either its `runId` is one of the chain's
  rounds or its command is `kalfa auto`. The second clause exists for the window before `SetRunID`, but it is not
  limited to that window: any live `kalfa auto` process holds every chain that has not ended, for as long as it runs.
- **Queue holder.** `RunQueue` writes `<stateDir>/queue/<queueId>.lock` right after choosing its queue, on both a new
  start and a resume, and removes it when it returns. The file is written whole, through a temp file and a rename. It
  holds the run lock's JSON shape: `pid`, `runId` (the queue id), `startedAt`, and `command` set to
  `kalfa auto --queue`. `QueueHolder` reads it and checks that pid. `ClaimQueue` refuses to proceed while a live pid
  holds the file (`queue <id> is already running (pid N, …); if no such kalfa process is running, remove <path>`)
  and replaces a stale one. `Release` removes the file
  only if it still carries this claim's pid and start time. Queue states are the `<id>.json` files, so
  `ReadQueues`, gc and the panel do not read the `.lock` file as a state.
- `kalfa status`:
  - For the current run's chain, when it has crashed, status prints
    `chain <id> stopped without ending (process gone); resume with kalfa auto --resume` in place of the
    `autopilot … · round … · <phase>` line. When the unfinished queue ran that chain, the hint is
    `kalfa auto --queue --resume`.
  - The queue line becomes
    `queue <id> stopped without ending (process gone); resume with kalfa auto --queue --resume`.
  - `--json` adds `"crashed": true` inside `autopilot` and `queue`, and only when it is true.
- Panel: `GET /api/overview`'s `autopilot` and `GET /api/queue`'s `queue` get the same `crashed` field, also only when
  true. The panel UI is unchanged.

## Consequences
- The status output and goldens of anything live or stopped are unchanged. Only crashed fixtures change. Tests that
  fabricate a running queue must now also write its owner file (`holdQueue` in the cli tests).
- A queue saved by an older version that is still running under that older binary reads as crashed, because that
  binary writes no owner file. The binary is replaced as a whole, so this only lasts across an upgrade made mid-queue.
- A queue killed with `kill -9` leaves its owner file behind with a dead pid. That reads as crashed, which is correct,
  and the next claim replaces the file.
- While any live `kalfa auto` holds the run lock, every chain that has not ended reads as running, including a
  crashed chain A that a newer chain B left behind. Status shows A only when the current run record is A's, and B's
  round replaces that record within seconds. `--if-needed` would refuse to take the lock anyway.
- A chain that crashes before its round zero writes `state.json` is not found by `kalfa status`, which finds chains
  only through the current run record. `--if-needed` judges it as crashed and resumes it.
- After a reboot a reused pid can make a dead queue owner look alive. `--queue --resume` then refuses, and
  `--if-needed` reports the queue as running. The refusal names the owner file to remove.
- Pid reuse makes a dead holder look alive, as ADR 0003 and 0005 already accept for runs.
- The run lock is unchanged. ADR 0096's `kalfa stop` logic for stale autopilot locks is unchanged.

## Alternatives considered
- **Judging a queue by the run lock alone.** Rejected because of the planning gap described in Context.
- **Writing a `pid` into the queue state.** Rejected because the state is validated, shared with older binaries and
  shown by `queue list`. ADR 0003 also rejects writing liveness into state, since it goes stale the moment the process
  dies.
- **Counting a recorded `lastStop` as crashed when its process is gone.** Rejected because it would replace the
  existing `stopped (…)` wording for clean stops, and "process gone" says nothing new about them.
- **Matching the run lock on the chain id.** Rejected because the lock never holds the chain id.
