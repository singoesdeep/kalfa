# 0144. List an attempt's landing gate logs when the reconciled results hold landing results or the latest execution's command start cites them

- **Status:** accepted
- **Task:** T14
- **Reversal cost:** trivial

## Context
This supersedes ADR 0120. Review finding 20261207-095021:F6.2:1 points at
a consequence 0120 accepted: an execution killed during its landing check
journals the gate's `command_started` but never `landing_gates`, so
`currentFiles` in `src/panel/ui/js/views/history.js` hid that execution's
own landing logs. Those are the only evidence of what the landing check was
doing when the runner died.

0120's reason for the filter still holds: a rerun writes into the same
`artifacts/<task>/<attempt>/` directory, and a landing log an earlier
execution left there must not be listed beside a rerun that did not run the
landing check. Files carry no execution of their own, so the journal must
say which ones the current execution wrote.

The runner's gate observer (`gateObserver` in `src/runner/runner.ts`)
journals `command_started` with `phase: 'gate'`, the gate's `name`, and the
`stdoutPath`/`stderrPath` of the sinks it opened under `landing-gates/` for
a landing check. The event's phase does not distinguish lane gates from
landing gates; the cited paths do.

## Decision
- `walkAttempt` in `src/panel/ui/js/lib/artifacts.js` also collects
  `cited`: the attempt-relative paths (`landing-gates/test.stdout.log`)
  of every `stdoutPath`/`stderrPath` on a `command_started` event of the
  attempt that lies under `/artifacts/<safeName(task)>/<attempt>/`.
  Backslashes are normalised to forward slashes first. The set is cleared at
  each execution boundary of the attempt (`task_worktree`,
  `attempt_start`), like the gate results, so it names only the latest
  execution's commands. `attemptCitedFiles(events, taskId, attempt)` exports
  it.
- `currentFiles` keeps 0120's rule (no filter when the reconciled results
  hold landing results or the journal shows no execution of the attempt)
  and otherwise removes a `landing-gates/` file only when the cited set does
  not contain its attempt-relative path.
- The cited set is read from the same events the results were joined from
  (`journalled`): for an attempt History shows from its record alone
  (`stale`), that is no events, so nothing is cited and 0120's behaviour
  holds unchanged.

## Consequences
- A runner killed during its landing check leaves its landing logs listed,
  under the gate's name with no result, as soon as the gate started.
- While a landing check is running, its logs are now listed from its
  `command_started`, rather than hidden until `landing_gates` as 0120
  described.
- A landing log the latest execution did not cite (an earlier execution's,
  or a gate of the same name the rerun did not reach) stays hidden. A log
  the latest execution cites and overwrote shows that execution's output.
- A stale attempt's landing logs stay hidden even when the journal's latest
  execution cites them: its record may be from a newer, unseen execution.
- The filter now relies on `command_started` carrying the sink paths. An
  execution with artifacts disabled writes no logs, so nothing is lost; a
  future runner change that stopped journalling the paths would bring back
  the hiding this record removes.
- Only `landing-gates/` is filtered, as in 0120.

## Alternatives considered
- **Keep any `landing-gates/` file once the latest execution journalled a
  landing `phase` event:** an earlier execution's log for a gate the rerun
  never reached would be listed as the rerun's.
- **Match by gate name instead of path:** the cited paths are exact, and
  name-to-file mapping goes through `safeName`, which can map two names to
  one file.
- **Reject the finding:** the logs are genuine evidence of the killed
  execution and the journal already names them, so hiding them has no
  justification.
