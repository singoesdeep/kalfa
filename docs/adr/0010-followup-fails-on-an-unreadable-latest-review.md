# 0010. `kalfa followup` fails, writing nothing, when a task's latest review artifact is unreadable

- **Status:** accepted
- **Task:** K4
- **Reversal cost:** trivial

## Context
SPEC W4 has followup read the findings of each task's last reviewed attempt
(the newest attempt directory holding `review.findings.json`). It does not say
what to do when that file exists but cannot be read, is truncated or is not
JSON, or parses without a `findings` array. The first version skipped such a
task silently, so followup could succeed and publish a ledger, a findings list
and a plan that omitted real findings, or even report "no open findings".
Review rejected that.

## Decision
`readRunFindings` throws an error naming the artifact by its path under the
state directory (`.kalfa/runs/<run>/artifacts/<task>/<attempt>/review.findings.json`)
and the cause: `cannot read …`, `… is not valid JSON: …`, or `… has no "findings" list`.
`followup` catches it and exits 1 with `kalfa: <message>` before writing
anything: no ledger, no findings document, no plan. It does not fall back to
an earlier attempt's review, because the earlier review describes code that
the later attempt replaced. An empty `findings` array is still valid and means
"no findings". Malformed individual entries inside a valid list keep their
existing lenient handling.

## Consequences
A single corrupt artifact blocks followup for the whole run until a human
repairs or removes it. Removing the file makes followup treat the previous
reviewed attempt as the latest, which is an explicit human choice rather than
a silent one. Output stays all-or-nothing, matching the malformed-ledger and
plan-overwrite refusals.

## Alternatives considered
- Skip the task and warn: still publishes an incomplete plan and ledger, which
  is the problem review flagged.
- Fall back to the previous reviewed attempt: silently uses stale findings.
- Record a placeholder "unreadable review" finding: invents ledger entries
  with no stable source and is machinery the spec does not ask for.
