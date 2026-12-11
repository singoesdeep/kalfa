# 0212. Three ported runner tests that use a reviewer drive the same code path without one until the review step lands

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
T6 ports every `it(...)` of ten describes of `tests/runner.test.ts`, except
"records the dispute in BLOCKED.md so a human can adjudicate", which is left
for T8. The same task leaves the reviewer out of the runner (`// G3:review`):
a task always proceeds as if review were off.

Three more cases in those describes use a stubbed reviewer:

- "does not punish a retry for leaving an earlier attempt's correct work
  alone". The reviewer's false blocker is what causes attempt 2.
- "flags the run total as incomplete when an agent cannot report its cost".
  The unknown cost comes from a codex reviewer.
- "lets the gates and the reviewer see work that was committed away". The
  assertion reads the diff the reviewer saw.

Ported literally, none of the three can pass without the review step.
Skipping them would leave the behaviour each one guards untested.

## Decision
Keep each case as a subtest with its name and its assertions. Each one
drives the same in-scope code path without a reviewer, and a comment names
T8 and this record:

- **Retry.** A gate fails attempt 1 because it looks for a flag file inside
  `.git`, where the tree hash cannot see it. The attempt-2 stub creates the
  flag and changes nothing in the tree. This is the "no work" check measured
  against the last commit, the code the test guards.
- **Accounting.** The builder stub reports `costKnown: false`, which goes
  through the same `noteCost` the reviewer's cost goes through.
- **Committed-away work.** The gate `git diff HEAD --name-only` reports the
  uncommitted diff. That is the view the reviewer gets, and the test asserts
  the gate's recorded output names the file.

## Consequences
- The guarded behaviour is tested now, on Windows and Ubuntu.
- T8 should add the reviewer-driven form of each case beside these or
  instead of them, along with the dispute case. The flag-in-`.git` gate
  depends on `.git` being a directory, which holds for the test repositories
  `newRunnerRepo` creates.

## Alternatives considered
- **`t.Skip` until T8.** Rejected. It leaves three guarded regressions
  untested in the meantime, and the task treats a skipped test as a failure.
- **Port a minimal reviewer into T6 for these tests.** Rejected. It is T8's
  scope, and doing it here would put a half-built review step into the
  runner.
