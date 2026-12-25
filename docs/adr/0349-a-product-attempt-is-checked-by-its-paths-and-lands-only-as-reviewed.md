# 0349. A product attempt fails on any path outside its output, and only the tree the reviewer was given lands

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** moderate

## Context

The task fixes what is checked and when. It left open how "pending" is
measured when tasks are not committed (`commit_per_task: false`), which
attempt outcome a failed check has (the state schema knows four, and an older
Kalfa refuses a fifth), and what happens in three cases it does not name: a
link that is in the repository before anything runs, a reviewer that writes
(a codex reviewer defaults to `workspace-write`), and
`stash_failed_work: false`, where abandoned work is swept into Kalfa's
next bookkeeping commit.

## Decision

`runTaskAttempts` stays the one loop; `internal/runner/product.go` has the rest.

- Changes are `git.ChangedPaths` against `HEAD`, or without a commit per task
  against the tree the task started from. Deletions count, and a moved file
  counts under both names. The index is reset to that base first.
- `TASKS.md`, `BLOCKED.md` and `docs/adr/README.md` are never stray and never
  part of a product. A task whose output is one of them is blocked.
- Any ignored file, link, or nested repository in the output fails the attempt:
  the reviewer would judge something that is not what gets committed.
- A failed check is outcome `gate_failed` with feedback from `product check`. It
  replaces "the working tree was unchanged" for these tasks.
- An output reached through a link blocks the task before its first attempt. On
  later attempts only a `command` producer is stopped by one; an agent may
  repair the link it made.
- The tree is hashed before the review. After a pass, any path that differs from
  it is a failed review.
- With a commit per task, a blocked product is always stashed, whatever
  `stash_failed_work` says.
- The review runs through `invokeReview` and the shared budget, pause and error
  code. `blockingFindings` on the attempt counts the criteria that are not met
  as well as the blocking findings.
- The choice of agents is journalled on `attempt_start`: `producer` and
  `reviewer` are labels, `producerRole` and `reviewerRole` the config's roles.
- State does not hold a stored verdict to the three known ones, so a newer
  verdict does not stop a resume.
- A `command` producer's output is a directory when it ends in `/`, is one on
  disk, or has no extension.

## Consequences

- Both commit sites stay as they were, and what they commit is what was judged.
- A gate that always writes undeclared files makes every product task it runs on
  fail. It has to declare them as outputs or git has to ignore them.
- A `command` producer cannot clean up after itself: a stray file it once wrote
  fails its later attempts too.
- A reviewer that leaves files behind costs attempts although the work was good.
- An output directory that already holds files gives all of them to the reviewer
  and lists all of them as products, not only the new ones.
- The board words a failed check as "a gate failed".

## Alternatives considered

- **Removing stray files instead of failing**: it would hide what the agent did,
  and could delete something a gate needs.
- **Committing only the output**: both commit sites would need a second mode,
  and the stray files would stay for the next task to trip over.
- **`git status`**: a file taken out of the index and put back reads as
  changed, and it cannot leave out earlier uncommitted tasks.
- **A new attempt outcome**: an older Kalfa could not resume the run.
