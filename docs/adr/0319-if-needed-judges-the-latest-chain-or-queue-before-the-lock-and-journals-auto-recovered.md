# 0319. `--if-needed` judges the latest chain or queue before taking any lock, resumes a queue's chains through the queue, and journals `auto_recovered`

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
H3 asks for `kalfa auto --resume --if-needed`. It resumes the latest chain or queue if it crashed or stopped
`interrupted` or `provider_unavailable`. Otherwise it exits 0 and prints why there is nothing to resume, and it
journals `auto_recovered` with what it found. The task left open five points:

- what "latest" means when both chains and queues exist;
- what to do with a chain that a queue ran;
- how it relates to plain `--resume`, which picks the newest chain that has not ended;
- how `--queue` combines with it;
- where the event goes when there is nothing.

## Decision
- **Where the judgement runs.** `auto.JudgeRecovery` runs in the CLI action after the config loads and before
  `RunAutopilot` or `RunQueue`. A live holder therefore produces `nothing to resume: … is running (pid N)` and exit 0,
  not a lock error.
- **The candidates.** There are two: the newest queue, and the newest chain that no queue references (as initial-plan
  chain, current chain or goal chain). The one with the later `startedAt` wins, and the queue wins a tie. A queue's
  chains are judged through their queue, because resuming such a chain bare would not carry on to the queue's next
  goal.
- **Outcomes.** The judgement uses ADR 0318's conditions:
  - `crashed` and `stopped` are resumed. For `stopped`, `found` is the recorded stop.
  - `ended` and `running` are not resumed. They print `nothing to resume: chain|queue <id> ended (<reason>)` or
    `… is running (pid N)`.
  - When neither candidate exists, the message is `nothing to resume: no autopilot chain or queue in this repository`.
  - Every case that resumes nothing exits 0.
- **How a chain is resumed.** `RunAutopilot` is called with the new `Options.ResumeChainID`, so it resumes exactly the
  chain that was judged, not "the first chain that has not ended". A queue is resumed as `--queue --resume`.
- **`--queue --resume --if-needed`** judges only the newest queue. `--if-needed` without `--resume` is refused with
  `--if-needed needs --resume`.
- **The `auto_recovered` event.** It is journaled under the chain or queue id, with `kind`, `chainId` or `queueId`,
  `found` and `resumed`. When nothing was found it has only `found: "none"` and `resumed: false`, under an empty
  `runId`. The panel's latest-autopilot-event index skips `auto_recovered`, so a scheduled no-op does not replace
  a chain's `auto_end` in the overview. `journal.Describe` renders it as
  `autopilot recovery · chain <id> crashed · resuming`.

## Consequences
- A scheduler or logon job can run `kalfa auto --resume --if-needed` unconditionally. It exits 0 whenever there is
  nothing to do. Once a resume starts, its exit code is the chain's or the queue's.
- A crashed chain left behind by `kalfa auto --new` (ADR 0320) is not resumed once a newer chain exists, because only
  the latest is judged. Plain `--resume` still reaches it while it is the newest chain that has not ended.
- An older standalone chain that crashed while a newer queue exists is not considered.
- `auto_recovered` exists only in Go. A TypeScript describe would print nothing for it.

## Alternatives considered
- **Reusing plain `--resume`'s lookup** (the first chain that has not ended). Rejected because it would resume an old
  chain behind a newer ended one, and a queue's chain without its queue.
- **Exiting non-zero when something is running.** Rejected because the handoff asks for exit 0 with a reason
  whenever nothing is resumed.
- **Making `--if-needed` conflict with `--queue`.** Rejected because the panel's catalogue check needs these
  conflicts to stay a simple chain. Narrowing the judgement to the queue is also a useful meaning of the combination.
