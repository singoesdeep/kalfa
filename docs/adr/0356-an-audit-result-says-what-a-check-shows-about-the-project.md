# 0356. An audit result separates what a check shows about the project from what the machine lacks, and a flaky check reports its failing run

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
`audit.RunChecks` gives each candidate one outcome. The task defines the
outcomes one by one. It leaves open which wins when several fit, which of a
flaky check's two runs the exit code and tail come from, what a cancelled run
returns, what `SetupResult.Commands` holds when nothing was run, and what
happens to checks after a failed setup or a log that cannot be written.

## Decision
- The outcome is the first that fits: missing-tool (the command is not run),
  timed-out, passed, needs-setup, failed. Only a passed check is run again, and
  then any other result, a timeout included, is flaky.
- A flaky check has the exit code and tail of the run that failed, the larger
  duration and memory of the two, and the logs of both.
- `ExitCode` is -1 for a command that was not started or has no exit code, as
  in `types.GateResult`.
- On Windows a program in the check's directory (`gradlew.bat` for `gradlew`)
  counts as present, because cmd.exe finds it there.
- When ctx is done, the results of the checks that had finished are returned
  with ctx's error. The interrupted check is left out.
- `SetupResult.Commands` lists the install commands even when they were not
  run; `Ran` and `Ok` tell what became of them. The checks still run after a
  failed setup. Setup takes no gate slot, as in a run (ADR 0331).
- Output is redacted per stream and line by line, and only then merged and cut
  to the tail, so a cut cannot leave half a secret that no pattern matches. The
  tail is redacted once more as a whole, for secrets of several lines.
- A log that cannot be created is reported through `Progress` and left out of
  `LogPaths`. The check runs all the same.
- Lists are never null (ADR 0354).

## Consequences
- A report can treat `failed` and `flaky` as problems of the project, and the
  other outcomes as something the audit could not find out.
- needs-setup goes by the program's name. A `make lint` that is really broken
  reads as needs-setup until the audit runs with setup.
- A program that lives in the dependencies, such as `vendor/bin/phpunit`, is
  reported as a missing tool when they are not installed.
- A secret of several lines is masked in the tail but not in the log files.
- In the tail the two streams are merged by whole lines, so a progress line
  without a newline appears only when it ends.
- A check's whole output is held in memory until it ends, a few times over
  while it is redacted and searched.

## Alternatives considered
- **The first run's exit code and tail for a flaky check.** They show a pass,
  and the reader wants to see the failure.
- **Stopping after a failed setup.** Checks that need no dependencies still
  tell something.
- **Redacting `GateResult.Output`.** It is already cut, possibly inside a
  secret.
