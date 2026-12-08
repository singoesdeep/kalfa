# 0151. A replan planner's provider stop keeps the run stop and carries the `planner unavailable` diagnostic on `ProviderPaused`

- **Status:** accepted
- **Task:** F1.7
- **Reversal cost:** trivial

## Context
This record answers review finding 20261207-110428:T2:1.

ADR 0123 made `requestRevision` return `planner unavailable: <provider>: <message>`
when a run carries `providerFailure`, as docs/QUEUE.md Q1 requires. It also
left `ProviderPaused` handling unchanged.

In a real run that message was never produced:
- The runner always wraps the replan planner in `ProviderWait.wrap`.
- At `src/runner/provider-wait.ts:113`, `ProviderWait.invoke` consumed
  `run.providerFailure` and threw a plain `ProviderPaused('provider unavailable: ...')`.
- `requestRevision` caught that and returned `{ paused: true, error: 'provider unavailable: ...' }`.
- So the run journaled `replan_skipped` with the generic reason, and nothing
  reached BLOCKED.md.

Two rules bear on the fix:
- docs/AUTOPILOT.md A0 and ADR 0050 say a provider that gives up stops the
  run resumably, with nothing marked blocked.
- `src/cli/auto.ts` and `src/cli/program.ts` recognise that stop by the
  `provider unavailable: ` prefix of `stoppedEarly`.

The finding asks for the planner's diagnostic while keeping `ProviderPaused`
control flow and transient waiting.

## Decision
- `ProviderPaused` takes an optional second argument:
  `failure?: { provider: string; failure: ProviderFailure }`.
- When the wait gives up, it still sets its shared stop, reports
  `provider_unavailable`, and aborts the other waits, all unchanged. It then
  throws a new `ProviderPaused` with the same reason and with `failure` set
  (the provider and the failure, message redacted to its first line). Only
  the call that gave up carries `failure`. A `check()` in another lane, or a
  user abort, still throws a plain `ProviderPaused`.
- `requestRevision` reads `failure` and returns `paused: true`,
  `plannerUnavailable: true`, and
  `error: plannerUnavailableMessage(provider, failure)`.
- `replanAfterBlock`'s paused branch is otherwise unchanged:
  - The spend goes on the blocked task.
  - It journals `replan_skipped`, whose `reason` is now the
    `planner unavailable: ...` line.
  - It returns `skipped`.
- When `plannerUnavailable` is set and the planner did not also change the
  repository, it also appends this to BLOCKED.md:
  `### Not replanned after <id>` /
  `- planner unavailable: <provider>: <message>. The run stopped; its dependents were left pending.`
- No `ReplanRecord` is added, so it does not count against `max_replans`, and
  `replan_failed` is not emitted. The run's `stoppedEarly` stays
  `provider unavailable: <provider>: <message>`.

## Consequences
- The run stops and resumes exactly as A0 and ADR 0050 say. The report now
  says it was the planner's provider: in the `replan_skipped` reason and in
  BLOCKED.md.
- This changes one Consequence of ADR 0123: the `requestRevision` message is
  now produced for wrapped planners too, through the thrown error rather than
  `run.providerFailure`. 0123's decisions stand.
- `replan_failed` stays reserved for replans that used up a replan and fell
  back to skipping dependents. `watch` prints "dependents will be skipped"
  for it, which would be false here.
- Code that catches `ProviderPaused` and wants the role-specific cause must
  read `failure`. `message` remains the run-level reason.

## Alternatives considered
- Return the failed run from the wait for the planner, so the replan fails,
  dependents are skipped, and the run goes on. Rejected:
  - It drops A0's resumable stop for the planner.
  - It uses up a `max_replans` slot on an outage.
  - It skips dependents for good, when a resume would have run them.
- Change the stop reason itself to `planner unavailable: ...`. Rejected: the
  CLI recognises a resumable provider stop by the `provider unavailable: `
  prefix.
- Emit `replan_failed` without a `ReplanRecord`. Rejected: its readers
  (`watch`, the console) say the dependents will be skipped.
