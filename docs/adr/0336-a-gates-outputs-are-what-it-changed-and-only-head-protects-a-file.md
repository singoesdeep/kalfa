# 0336. A gate's outputs are what it changed, and only being in HEAD keeps a matching file in the worktree

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
docs/VISUAL.md V1 says a gate's matching files are copied and deleted, and
that a passing gate whose `outputs` matched nothing fails. It does not say
what happens to files that matched before the gate ran, to files the project
commits, or how globs treat case. A builder may have run the same command, so
a match alone proves nothing. Kalfa stages everything before the gates
(`TreeHash`), so the index does not say what is the project's own.

## Decision
`internal/gates/outputs.go` runs after the gate's processes are gone and
before `OnFinish`, whether the gate passed, failed, timed out or was
cancelled.

- **Stale files.** Size and modification time of every match are recorded
  before the gate starts. Only a match that is new or differs afterwards
  counts as produced. An untouched, uncommitted match is still copied and
  deleted.
- **Committed files.** `git.HeadFiles` lists HEAD with one `git ls-tree`,
  after the gate. A committed match the gate changed is copied, counts as
  produced and stays; one it did not change is ignored. Outside a repository
  or without commits nothing is committed. Any other git failure fails the
  gate and leaves every file where it is.
- **Case.** Globs go through `GlobToRegExp`, so they ignore case on every
  platform. Relative paths carry the case the disk has, not the glob's, and a
  file that differs from HEAD's name only in case is the committed one when
  the disk says both names are the same file.
- **Bounds.** The worktree's own `.git` (a file in a linked worktree) and
  `.kalfa` never match, and no link is followed. A directory that cannot be
  read does not match.
- **Messages.** Missing outputs, a failed copy and a failed delete set `Ok`
  false and keep the exit code. Their lines lead the output of a command that
  passed and follow that of one that failed.
- **No hook.** Without `SaveOutput` the caps do not apply and
  `SkippedOutputs` stays empty: nothing was left out because of a cap.

## Consequences
A screenshot left by the builder cannot make a silent gate pass, and a
baseline image in the repository survives a gate whose glob covers it.

- A gate that skips work when its output is up to date fails as missing. It
  has to write the file every time.
- Uncommitted files of the user's that match a glob are deleted, also with
  `isolation.mode: none`, and a file whose name differs only in case matches
  on Linux too. A glob should name a directory of its own.
- Stale files are copied too and use up the caps, in path order.
- A rewrite with the same size and the same modification time is not seen.
- A changed committed file stays in the diff and is committed with the task.
- HEAD has a submodule as one entry, so files committed inside a submodule
  are not known to be committed, and a glob reaching into one deletes them.
- A file held for longer than 2 seconds fails the gate.

## Alternatives considered
- **Any match counts as produced**, as V1 literally reads. A builder's own
  files would hide a gate that does nothing.
- **Deleting matches before the gate starts.** It makes every later match
  new, but loses the files when the gate then cannot start, and would touch
  committed files.
- **`git ls-files` for what is committed.** It lists what Kalfa has just
  staged, which is every output.
- **Treating a git failure as nothing committed.** Simpler, but it would
  delete the project's files because git could not answer.
- **A case-sensitive matcher.** A second glob dialect beside
  `protected_paths`, or a new dependency.
