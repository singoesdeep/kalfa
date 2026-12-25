# 0347. A criteria review counts only verdicts it can hold the reviewer to, and blocks otherwise

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** moderate

## Context

`docs/BEYOND-TESTS.md` B3 and the task fix the verdicts, the three outcomes
and that the review fails closed. They left open what the outcome is when
there is no answer at all, what a budget stop is when codex had already written
its answer (`Ok` with `BudgetExceeded`), when contradictions are looked for,
and what "discarded the way CheckFindings does it" means: `CheckFindings`
refutes only findings whose `claim` is `file_changed`.

## Decision

`review.ReviewCriteria` returns a `CriteriaResult` with the verdicts, the
dropped ones, an outcome, and a `Review types.ReviewResult` with the findings,
the cost, the capture paths and the error.

- With `Review.Error` set the outcome is `block`. A caller that wants to ask
  again looks at the error first. An error from `Invoke` is returned as is.
- A budget stop is an error even when an answer was written. `ReviewTask` keeps
  using such an answer.
- Contradictions are looked for among all verdicts for a criterion, before any
  is dropped for another reason. The same verdict twice counts once.
- Findings go through `CheckFindings` against the given files, whatever
  `policy.verify_review_claims` says, with reasons that speak of given files.
  A finding whose claim is `other` or absent stands.
- No criteria, or no files, is a block, without asking the reviewer.

## Consequences

- The runner can use the code it has for a `ReviewResult` for the cost, the
  journal and the discarded findings.
- An answer that was paid for is thrown away at a budget stop.
- A reviewer that labels a finding about a file it never saw `other` can cost
  an attempt. The prompt says what the label means; nothing enforces it.
- `PathsMatch` accepts an equal base name, so a verdict on `other/icon.png`
  counts when `assets/icon.png` was given.

## Alternatives considered

- **Discarding findings by their file alone**: "`small.png` is missing" names a
  file that was not given, and dropping it could turn a retry into a pass.
- **A fourth outcome for errors**: the task names three.
- **Embedding `types.ReviewResult`**: its `MarshalJSON` would be promoted and
  leave the verdicts out of the JSON.
