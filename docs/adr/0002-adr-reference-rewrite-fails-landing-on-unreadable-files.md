# 0002. Fail the landing when an ADR reference rewrite cannot read or write a changed file

- **Status:** accepted
- **Task:** K2
- **Reversal cost:** trivial

## Context
`rewriteAdrReferences` walks every file a lane changed since its base and
rewrites references to renumbered decision records. Some of those paths no
longer exist (the lane deleted them), and some may fail for other reasons
(permissions, I/O). An earlier version caught every filesystem error and
skipped the file, which could leave a stale reference to the wrong ADR on the
run branch with no signal. W3 does not say how filesystem failures should be
handled.

## Decision
`ENOENT` and `ENOTDIR` from `lstatSync`, `realpathSync` or `readFileSync` mean
the path is gone, and the file is skipped. Any other error, and any error from
the write, is rethrown as an `Error` whose message names the affected
repo-relative path ("rewriting ADR references: cannot read <path>: ...") with
the original error as `cause`. The rewrite runs before the lane's commit, so a
throw stops the landing before anything reaches the run branch.

## Consequences
A run can no longer land a task with references left pointing at the wrong
record. The downside: an unreadable file the lane changed (for example one a
tool left locked on Windows) now stops the landing instead of being skipped,
even if it never mentioned an ADR. The error propagates out of `laneLand`
the same way a failing `git.commitAll` there would; it is not turned into feedback, so it will not be
retried automatically as a fixable attempt failure. Files rewritten before
the failure stay rewritten in the lane worktree, which is not committed.

## Alternatives considered
- Skip every error (the earlier behaviour): rejected on review, because it hides stale references.
- Turn the error into a failed attempt with feedback: the agent cannot fix a
  permission or I/O problem on the host, so a retry would fail the same way.
- Check readability up front with `accessSync`: racy, and the read can still fail.
