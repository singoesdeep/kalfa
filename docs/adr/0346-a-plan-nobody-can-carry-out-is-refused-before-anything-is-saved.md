# 0346. A plan nobody can carry out is refused before anything is saved, and fails only its goal in a queue

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** moderate

## Context

The check has to run in `kalfa validate`, `kalfa run`, `kalfa auto` and the
queue. The task left open where in each it sits, which plan a resume checks, and
what a queue does with a goal whose generated plan fails it.

## Decision

- `capability.Require` is the one check. It returns before `Detect` when the
  plan has only build tasks. Its error is a `*PlanError`, or wraps the context's
  error when that ended during the detection.
- `kalfa run`: after the preflight, before the lock. `--dry-run` starts no run
  and is not checked. `kalfa auto`: before a new chain is saved or an unfinished
  run is abandoned. A resumed chain is checked on the plan of the round it
  continues, when that round is about to run.
- `kalfa auto --queue`: the hand-made plan is read and checked before `--new`
  abandons a queue. A goal's generated plan is checked before it is committed;
  when it fails, the goal is `failed` with the reason and the next goal runs.
- A resume checks the whole plan, finished tasks included.
- The probe is a field: `cli.Env`, `auto.Options`, `queue.QueueOptions`.

## Consequences

- A refused command leaves no chain, queue or run state behind.
- A goal the agents cannot do costs its planning call, not the whole queue.
- A later round is not checked when it starts: a config reloaded between rounds
  can take a capability away, so the runner must still handle `Pick` failing.
- Resuming is refused even when the only task that lacks an agent is done.
- A queue checks a plan and its chain checks it again, so the CLIs are probed
  twice. Each probe is a local command.
- An unreadable `kalfa.plan.json` now also stops `--queue --new` before the old
  queue is abandoned; it used to be abandoned first.

## Alternatives considered

- **Letting the chain refuse a goal's plan**: the queue would stop, and every
  resume would meet the same plan.
- **Checking in `config.RenderValidate`**: `config` cannot import `capability`.
- **A package variable for the probe**, like `newRunInvoker`: tests that run in
  parallel would share it. `Env.Service` is injected as a field too.
