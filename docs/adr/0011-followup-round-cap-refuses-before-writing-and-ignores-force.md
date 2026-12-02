# 0011. `kalfa followup` refuses a round past `policy.max_followup_rounds` before writing anything, and `--force` does not lift it

- **Status:** accepted
- **Task:** K5
- **Reversal cost:** trivial

## Context
SPEC W5 says followup computes the round as the parent's round plus 1, from the ledger,
refuses past `policy.max_followup_rounds` (default 3), and prints the remaining open
findings as residual risk. It does not say what "past" counts, whether the refusal
writes the ledger, how it ranks against the W4 plan-file refusal, whether `--force`
overrides it, or which findings count as "remaining". The round is already computed by
`roundFor` (ADR 0008): the original run is round 1, its follow-up run round 2, and so on.
Followup reads no config today, and works in a repository without one.

## Decision
- **Cap.** Refuse when the round of the run being followed up is greater than
  `max_followup_rounds`. With the default 3, followup plans after rounds 1, 2 and 3, and
  refuses on the round-4 run. `policy.max_followup_rounds` is an int ≥ 1, default 3, in
  `PolicySchema`; `followup()` takes it as `maxFollowupRounds` (default
  `DEFAULT_MAX_FOLLOWUP_ROUNDS = 3`). The CLI loads the config only if a config file
  exists; an invalid one fails the command.
- **Refusal writes nothing.** No ledger, findings list or plan, exit code 1, like the W4
  refusal.
- **Order.** The cap is checked after the ledger is read and before the plan-file check,
  because a follow-up run finds its parent through the plan that is still in place, so the
  plan-file refusal would almost always hide the cap. `--force` does not lift the cap; to
  go further, raise `max_followup_rounds`.
- **Residual risk.** Every `open` entry of the ledger as it would be after merging this
  run's findings (in memory only), so this run's new findings, the ones the operator most
  needs to see, are listed. Printed one per line in the plan's finding format, with a
  severity count, followed by the round trend (ADR 0012).

## Consequences
- An operator at the cap gets the list but no ledger entries for the last run; raising the
  cap and re-running records them.
- A malformed ledger now fails before the plan-file check; both fail with nothing written,
  so only the message differs.

## Alternatives considered
- **Recording the last run's findings, then refusing only the plan.** Leaves "refuses"
  half-done and unlike the W4 refusal. Rejected.
- **Counting follow-up rounds from 0 (refuse when round ≥ max).** Would allow only two
  follow-up plans under the default 3. Rejected.
- **Letting `--force` override the cap.** `--force` is the routine way past the existing
  plan file, so the cap would never bind. Rejected.
