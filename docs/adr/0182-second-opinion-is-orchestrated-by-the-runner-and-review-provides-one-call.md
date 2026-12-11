# 0182. The second opinion is orchestrated by the runner (G3); `internal/review` provides only the single review call

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** moderate

## Context
`src/review/` holds the review payload parser, the blocking filter, the
claim check and the non-convergence detector, and `reviewTask` runs one
review. The second opinion (re-asking the reviewer once, on the last
attempt, when the gates are green and a blocking finding would otherwise
stash the work) is not in `src/review/`. It lives in
`src/runner/runner.ts`, next to the budget checks (`this.budget`,
`this.grant`), the `second_opinion` / `second_opinion_skipped` journal
events, the phase updates and the run's `costStop`. A Go port could put a
"review with second opinion" helper in `internal/review`, or follow the
TypeScript split. The task that ports `internal/review` does not port the
runner, `internal/journal` or `internal/state`.

## Decision
`internal/review` provides only the single review: `ParseReviewPayload`,
`BlockingFindings`, `FormatFindings`, `CheckClaim`/`CheckFindings`,
`FormatDiscarded`, `SameFinding` and `DetectNonConvergence` now, and the
one review call (`reviewTask`, `inlineDiff`) in a later task. It has no
notion of attempts, budgets or a second call. The second opinion is ported
with the runner in G3 (`internal/runner`), which calls the single review
twice exactly where `runner.ts` does, and owns the budget gate, the journal
events and the phase changes.

## Consequences
The package boundaries match `src/`, so each Go file is checked against one
TypeScript file and the journal and budget code stay out of
`internal/review`. Until G3 lands nothing in Go asks for a second opinion;
a reader looking for it in `internal/review` will not find it and has to
look in the runner. A future change to when a second opinion is taken is a
runner change, not a review change.

## Alternatives considered
- A `ReviewWithSecondOpinion` helper in `internal/review`: it would need the
  runner's budget, journal and phase hooks passed in, either as a wide
  interface or as callbacks, and would diverge from the TypeScript layout
  the port is checked against.
- Porting the orchestration now against stubs: the runner, journal and
  state packages do not exist yet, so it could not be tested against the
  real collaborators.
