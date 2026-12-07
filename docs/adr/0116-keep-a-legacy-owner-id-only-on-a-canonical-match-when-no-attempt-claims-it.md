# 0116. Keep an unclaimed legacy owner's id only on a canonical path match

- **Status:** accepted
- **Task:** F5.2
- **Reversal cost:** trivial

## Context
ADR 0113 made `reconcileIds` in `src/followup/followup.ts` use `readsAs` in
two places. One is `legacyAttempt`, which finds the single attempt a legacy
entry (no attempt recorded, no attempt segment) belongs to. The other is the
final owner check, used when no single attempt claims that entry. `readsAs`
accepts the earlier collector's path reading (ADR 0108) when no finding at
the position matches canonically.

Suppose two attempts both report `.//src/panel/a.ts` with the same severity,
line and message, and a fixed legacy entry records `/src/panel/a.ts`. Then
`legacyAttempt` sees two matching attempts and returns `undefined`. The final
check then calls `readsAs` for each finding, and it accepts the legacy match
again. So the final attempt's finding inherited the fixed id and was never
planned, although the legacy spelling did not pick out one attempt
(review finding 20261207-082935:F4.2:1).

## Decision
This record supersedes the part of ADR 0113 that says the final check for a
legacy owner uses `readsAs`. When `attemptOf(owner)` is `undefined`, a
collected finding keeps the owner's id only if
`sameFinding(owner, f, collected, false)` holds. That is a canonical path
match, with no legacy path reading. Otherwise the finding gets
`<runId>:<task>:a<attempt>:<position>`. `legacyAttempt` still uses
`readsAs`, so the legacy reading still assigns an entry when exactly one
attempt matches it.

## Consequences
- The legacy path reading identifies an entry only when it selects exactly
  one attempt. Each finding it matches ambiguously is added as its own open,
  attempt-qualified entry. A fixed finding may therefore be re-planned, which
  costs a follow-up task but never silently drops a finding.
- Canonical matches behave as before. That includes an owner that several
  attempts match canonically, which ADR 0091 still covers.
- The ADR 0108 case still works: one attempt matches only through the
  legacy reading, `legacyAttempt` claims it, and the slot lookup keeps the id.

## Alternatives considered
- Pass the legacy-match ambiguity into the final check and reject only that
  case. This has the same effect with more state, so it was not chosen.
- Fall back to the latest attempt when several attempts match through the
  legacy reading. That is a guess the record cannot support, and it is the
  behaviour the finding reports as wrong.
