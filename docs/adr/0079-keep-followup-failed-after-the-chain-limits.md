# 0079. Keep `followup_failed` after the chain limits in the stop table

- **Status:** accepted
- **Task:** C2.1
- **Reversal cost:** trivial

## Context

Review finding 20261205-232222:A5:1 says the README stop table is in the
wrong order. The table lists every `followup_failed` case after
`converged`, `max_rounds`, `stalled` and `cost`. The finding says
autopilot reads the ledger and review artifacts before it applies those
rules, so an unreadable review ends the chain with `followup_failed` and
exit code 1 even when `max_rounds` is 0. It asks for findings and ledger
read failures to be listed after the runner stop reasons and before
`converged`.

The code no longer works that way. ADR 0077 (task E1.2) changed it after
the finding was raised:

- `collectFindings` in `src/auto/index.ts` reads the ledger (`readLedger`)
  and the run's review artifacts (`readRunFindings`). Autopilot calls it
  inside one `try` block and saves any failure as `evidenceError`.
- The runner stop reasons are returned first, which matches the top of
  the table.
- Next comes `chainLimit(chain, index, evidenceError === undefined)`.
  When the evidence cannot be read, `chainLimit` skips `converged` and
  `stalled`, because both need current counts. It still applies
  `max_rounds` and `cost`.
- Only when no limit applies does the round end with
  `reason: limit ?? 'followup_failed'`.
- Preparing and committing the follow-up (`commitFollowup`) runs after
  that, so those failures also come after the limits.

The `max_rounds` case of the test `reports %s when review evidence is
unreadable` in `tests/auto.test.ts` covers the finding's own example. It
writes a malformed `review.findings.json` with `max_rounds: 0` and expects
`max_rounds`, not `followup_failed`. The test's `followup_failed` case
expects that reason only when neither limit applies.

## Decision

Reject the finding and leave the stop table as it is. In the code, every
`followup_failed` case comes after the configured limits, as the table
shows. When evidence cannot be read, `converged` and `stalled` cannot be
established, so they do not apply. That fits the table's rule that the
first applicable reason wins. Moving read failures above `converged`
would document the behaviour that ADR 0077 replaced.

## Consequences

The table stays one ordered list that matches `src/auto/index.ts`. It
does not say that convergence and stall detection are skipped when the
evidence cannot be read. A reader has to infer that from "first
applicable rule wins" or read ADR 0077. If a later change checks the
evidence before the limits again, both this table and ADR 0077 need
replacing.

## Alternatives considered

- **Reorder the table as the finding suggests.** This would make the docs
  wrong about current behaviour: a chain at `max_rounds: 0` with an
  unreadable review ends `max_rounds` with exit code 0.
- **Add a separate row for read failures.** This would split one reason
  across two positions when there is only one in the code, so it was not
  done.
