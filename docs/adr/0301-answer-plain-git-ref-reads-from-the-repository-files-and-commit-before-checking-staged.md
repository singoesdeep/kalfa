# 0301. Answer plain git ref reads from the repository's files, and let CommitAll commit before checking what is staged

- **Status:** rejected (2026-12-11, before merge)
- **Task:** T4
- **Reversal cost:** trivial

## Rejection
Not merged. The test-speed run was scoped to test files; this record changed how Kalfa itself reads git state. Answering ref reads from .git files is a second implementation of git's ref resolution (packed refs, symbolic refs, worktree gitdirs, reftable, alternates), and a divergence would make the runner act on a wrong HEAD or branch in a real run. Saving about ten seconds in one test package is not worth that risk. git.go and worktree.go keep running git for every query; fastref.go, realdir_*.go and their tests were removed. internal/auto stays at about 49s (ADR 0300's numbers with this record in place no longer hold for that package).

## Context
T4 asks for `go test -count=1 ./internal/auto` to finish in under 30
seconds. After the test-file changes of ADR 0300 it still took about 39s.
The review of the first attempt rejected that result. It noted that
`internal/git` belongs to this task, so changes there that keep behaviour
the same are in scope.

Measurements on this machine (16 logical CPUs, Windows 11, Git for
Windows):

- The auto tests do all their agent work in-process with stubs. Almost all
  of their wall clock is spent starting git processes. One run of the
  package started 4,184 of them.
- A Go program that starts `git rev-parse HEAD` 400 times reaches about
  118 starts per second at 16 at a time. Raising the parallelism does not
  help. That works out to about 8.5ms of wall clock per git process for
  the whole test binary. At that rate, 4,184 processes take about 36s,
  which is the whole test time.
- Reaching 30s with room for run-to-run noise means starting about 1,300
  fewer git processes. Test-side changes (the fixture's one index refresh
  per test) and `internal/auto`'s own calls cannot remove that many.

The largest groups of git processes come from functions in `internal/git`
that `internal/runner` and `internal/auto` call on every round:

| Function | Git command | Processes |
|---|---|---|
| `HeadSha` / `HasCommits` | `rev-parse HEAD` | 753 |
| `BranchExists` | `rev-parse --verify refs/heads/<name>` | 352 |
| `CommitAll` | `add --all`, `diff --cached --name-only`, `commit` | 351 each |
| `CurrentBranch` | `rev-parse --abbrev-ref HEAD` | 288 |
| `TopLevel` | `rev-parse --show-toplevel` | 266 |
| `HeadTreeHash` | `rev-parse HEAD^{tree}` | 95 |
| `PruneWorktrees` | `worktree prune` | 80 |

`internal/git` is a port of `src/git/git.ts`. Its doc comment promised the
TypeScript's exact git argument lists. Changing how it answers is the
choice this record makes.

This record does not supersede ADR 0165. That record is about how the
package's private runner captures a git command's output, and the runner
is unchanged. Every git command that still runs goes through it as
before.

## Decision
`internal/git/fastref.go` answers these calls from the files under `.git`
when the repository is in its plain shape. In every other case, each
function runs exactly the git command it ran before. Any doubt goes to git,
so unusual cases and all error messages still come from git.

**The plain shape**
- None of `GIT_DIR`, `GIT_WORK_TREE`, `GIT_COMMON_DIR` or `GIT_NAMESPACE`
  is set.
- `<cwd>/.git` exists. It is either a directory, or a `gitdir: <path>`
  file whose directory has a `commondir` file (a linked worktree).
- The common directory has `objects/` and `refs/`, and there is no
  `reftable/` directory.
- A cwd below the top of the work tree always goes to git.

**The reads.** Nothing is cached: every call reads the files again.
- **`HeadSha` and `HasCommits`:** `HEAD` holds exactly a 40-character
  lowercase hex object name, or `ref: refs/heads/<name>`. In the second
  case the branch's loose ref file in the common directory holds exactly
  such a name.
  - An unborn branch, a packed branch, a SHA-256 repository, an odd
    branch name or odd file content goes to git.
- **`CurrentBranch`:** "HEAD" when `HEAD` is detached. Otherwise the
  branch name, but only if no ref that git's strict abbreviation would
  check exists, loose or packed: `<name>`, `refs/<name>`,
  `refs/tags/<name>`, `refs/remotes/<name>` and
  `refs/remotes/<name>/HEAD`. If one exists, git answers. It would print
  `heads/<name>`.
- **`BranchExists`:**
  - True when `refs/heads/<name>` is a loose ref holding an object name.
  - False when nothing exists under any name that git's lookup rules try
    for `refs/heads/<name>`, loose (file or directory, in the worktree's
    git directory or the common directory) or in `packed-refs`.
  - Names outside `[A-Za-z0-9._-]` components, and names with `..`, go to
    git.
- **`TopLevel`:**
  - It is answered only when `HEAD` has one of the two forms above, and no
    config file of the repository mentions `worktree`, `bare = true` or
    `include`.
  - The answer is the real path of cwd, as git computes it:
    - On Windows, `GetFinalPathNameByHandleW` with the `\\?\` prefix
      stripped and backslashes turned into slashes. This is what Git for
      Windows' `mingw_getcwd` and `strbuf_realpath` do. Only a plain
      drive-letter result is used.
    - Elsewhere, `filepath.EvalSymlinks` of the absolute path.
- **`HeadTreeHash`:** `HEAD`'s commit is read as a zlib loose object, and
  the answer is the tree named on its first line.
  - A packed commit, or any `refs/replace/` ref, goes to git.
- **`PruneWorktrees`:** skips git when the common directory has no
  `worktrees/` directory, because the prune then has nothing to do.

**`CommitAll`.** It still runs `git add --all` first. Then:
- Outside a merge, cherry-pick, revert or rebase, it runs
  `git commit --no-verify -m <message>` first. It runs
  `git diff --cached --name-only` only if the commit fails.
  - If nothing is staged, the result is `""` and no error, as before.
  - Otherwise the result is the commit's own error.
- While one of those operations is in progress, or when the work tree has
  a `.gitmodules` file, it checks before committing, exactly as the
  TypeScript does. Submodule ignore settings could make `git commit` and
  `git diff --cached` disagree about whether anything is staged. Those states are detected by
  `MERGE_HEAD`, `CHERRY_PICK_HEAD`, `REVERT_HEAD`, `rebase-merge`,
  `rebase-apply` or `sequencer` in the git directory. In them, a commit
  with nothing staged could succeed.

**Tests.** `internal/git/fastref_test.go` runs the git command each read
replaces and compares the results, values and error messages both. It
covers:
- a plain repository, a branch name with slashes, a subdirectory, a
  linked worktree, a detached `HEAD`;
- packed refs and packed objects, after `git gc`;
- an unborn branch, a tag named like the branch, a directory that is not
  a repository;
- a work tree reached through a junction (Windows) or a symbolic link
  (elsewhere), and `core.worktree` set;
- eight `BranchExists` names, including a directory prefix and a name
  that only the lookup rules find;
- `PruneWorktrees` with and without a registered worktree.

For the plain cases, the tests also check that the answer came from the
files. Three `CommitAll` cases cover nothing staged, a merge with nothing
staged (not committed, `HEAD` unchanged), and a commit that fails with work
staged (the commit's `GitError`).

**Result.** `internal/auto` starts 2,038 git processes instead of 4,184,
and takes about 22s instead of 39s. The measurements are in ADR
0300.

## Consequences
- Every package that calls these functions starts fewer git processes,
  including `internal/runner`, `internal/queue` and `internal/cli`, and
  real `kalfa` runs too.
- **Where the Go no longer matches the TypeScript.** In the plain case the
  Go answers without git, and the TypeScript does not. Answers that git
  would refuse:
  - **`safe.directory`:** a repository owned by another user, which git
    refuses as dubious ownership, gets answers from the files.
  - **Repository format:** an unsupported `core.repositoryformatversion`
    or unknown extensions do not stop these reads. Reftable and SHA-256
    repositories still go to git.
  - **No git on `PATH`:** these reads succeed in a plain repository.
    Every command that writes still needs git.
- **`CommitAll` side effects.** On an empty commit outside those states,
  git now also writes `.git/COMMIT_EDITMSG` and refreshes the index before
  it reports that there is nothing to commit. That costs one more git
  process than before. Every commit that has something staged costs one
  fewer.
- **Rules for later work.**
  - These reads assume git's files ref backend and git's lookup rules for
    ref names. A git release that changes either (for example, making
    reftable the default) would be caught by `fastref_test.go` on that
    git, not silently.
  - A function added to `fastref.go` must fall back to its exact git
    command, and must have a test that compares the two.
  - `TopLevel` decides whether config moves the work tree by scanning the
    config text, not by parsing it. That is crude, but it errs towards
    asking git.

## Alternatives considered
- **Cache `HeadSha`, `TopLevel` and similar per call site in
  `internal/runner` or `internal/auto`:** `internal/runner` belongs to
  another task. A cache would also need invalidation, which is harder to
  get right than rereading a few small files.
- **Parse `git commit`'s output for the new sha instead of reading
  `HEAD`:** the output is porcelain meant for people. The file read covers
  the same call.
- **Fold `CommitAll`'s steps into fewer commands, for example
  `git commit -a`:** `-a` does not add untracked files, so the result
  would differ.
- **Answer `TopLevel` with `filepath.Abs` on Windows:** git prints the
  final path. That path resolves junctions, the case on disk and 8.3 short
  names, which `filepath.Abs` keeps as given.
- **Use the `go-git` library:** a new dependency far larger than the five
  reads it would replace, with its own departures from git.
- **Leave `internal/auto` at 39s and record the miss:** this was attempt
  1's outcome, and review rejected it.
