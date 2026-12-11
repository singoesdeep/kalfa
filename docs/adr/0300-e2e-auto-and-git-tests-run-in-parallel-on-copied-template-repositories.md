# 0300. Run the e2e scenarios and the git tests in parallel, and build the auto and git fixtures from template repositories copied per test

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
`go test -p 4 ./...` is a gate on every task. The brief measured
`internal/e2e` at 55s, `internal/auto` at 54s and `internal/git` at 50s
under that gate's contention, and asked for each to come in under 30s run on
its own. ADRs 0297, 0298 and 0299 did the same job for `internal/cli`,
`internal/queue` and `internal/runner`. This record follows them and does
not supersede any of them.

Each package was measured on its own, one after another, on this machine
(16 logical CPUs), with `go test -count=1 -json ./internal/<pkg>`.

**Before:**

| package | `-json` package elapsed | wall clock |
|---|---|---|
| `internal/e2e` | 27.9s | 29s |
| `internal/auto` | 48.7s | 50s |
| `internal/git` | 30.1s | 32s |

What each package looked like:
- **`internal/e2e`:** `TestScenarios` (27.0s) ran its 13 scenario subtests
  one after another. Each scenario already had its own temp root and passed
  its whole environment to every process through `cmd.Env`.
- **`internal/git`:** no test or subtest called `t.Parallel()`. `newRepo`
  ran five git processes (`init -b main` and four `git config`) for every
  repository.
- **`internal/auto`:** every test and subtest that makes a repository was
  already parallel. Only `TestAutoStop` and `TestWriteReportParity` were
  sequential, and together they take 0.3s. The subtests' elapsed times
  summed to 672s, so the 49s was throughput, not structure.
  - A `GIT_TRACE` of one subtest (`ends with max rounds and a report`)
    counted about 110 git processes.
    - About 11 came from `newFixture`: `init`, four `config`, `add`,
      `commit`, `rev-parse`, `branch --show-current`.
    - 10 were `git maintenance run --auto` children of the runner's
      commits.
    - The rest came from `internal/runner` and `internal/auto`'s own
      production code.
  - A CPU profile of that subtest is 99% `runtime.cgocall`: the time is
    spent waiting on git processes. A bare `git rev-parse HEAD` costs 48ms
    here through `mingw64\bin\git.exe` and 66ms through the
    `cmd\git.exe` shim.
  - Raising `-parallel` to 48 made the package slower (47.7s), and
    lowering it to 8 made it slower too (54.0s). The machine is saturated
    on process starts at the default of 16. These two runs were taken
    before the template existed, with maintenance turned off through
    `GIT_CONFIG_*`.

## Decision
The three packages' test files change as described below. Those changes
alone left `internal/auto` at about 39s. To bring it under 30s,
`internal/git`'s production code also changes: it answers plain ref reads
from the repository's files, and `CommitAll` commits before it checks what
is staged. ADR 0301 records that decision.

**`internal/e2e`**
- Each scenario subtest of `TestScenarios` calls `t.Parallel()`. A comment
  says why that is safe: the subtest has its own root, and every process it
  starts gets its environment through `cmd.Env`. It writes no process-wide
  state.
- There is no template repository. The setup mirrors
  `scripts/e2e-parity.mjs` (ADR 0283), and a template would save only two or
  three processes per scenario.
- The scenarios' `sleepMs` setup steps are data from the goldens and are
  unchanged.

**`internal/git`**
- Every top-level test calls `t.Parallel()` except `TestGitError`.
  - `TestGitError` stays sequential. Its last subtest sets `PATH` with
    `t.Setenv`, which changes the whole process and panics under a parallel
    ancestor. A comment on the test says so.
  - That subtest itself stays sequential, with a comment. Its two siblings
    each make their own repository and are parallel.
- Every subtest calls `t.Parallel()` except where the subtests share their
  parent's repository:
  - `TestPendingDiff`: both subtests read the parent's repository.
  - `TestHeadPaths`: the second subtest edits it.
  - Each has a comment saying the subtests run in order.
- `newRepo` copies `emptyRepo`, a repository built once per test binary
  under `sync.Once`, in its own `os.MkdirTemp` directory. It is built with
  the commands `newRepo` used to run: `git init -q -b main`, the test
  identity, `commit.gpgsign false` and `core.autocrlf false`.
  - It has no commit and no index, so the copy needs no index refresh.
  - `TestMain` removes it after `m.Run`.

**`internal/auto`**
- `newFixture` copies `seedTemplate` into `<root>/repo`.
  - `seedTemplate` is built once per test binary under `sync.Once`, with
    the commands `newFixture` used to run: `git init`, the test identity,
    no signing, no CRLF conversion, `seed.txt`, and the same one-task plan
    `writePlan("T1")` writes, committed as `seed`.
  - After copying, the fixture runs `git update-index -q --refresh`, as in
    ADR 0299. The copied files have new timestamps, and a stale stat cache
    would otherwise show them as changed to a plumbing command that does
    not refresh.
  - `f.head` and `f.baseBranch` are read once from the template instead of
    once per fixture.
  - `TestMain` removes the template after `m.Run`.
- **The template sets `maintenance.auto false`**, as ADR 0299's runner
  templates do. No auto test is about git's housekeeping, and without it
  every commit the runner makes starts a `git maintenance run --auto`
  child. The setting is in the repository config, so the run worktrees
  share it.
- No test's parallelism changed. The two sequential tests,
  `TestAutoStop` and `TestWriteReportParity`, make no repository and take
  0.3s together.

No assertion was changed and no case was removed or skipped. The sets of
test names and results in `before-*.json` and `after-*.json` are identical
for each package: 53, 97 and 61 passes, with no skips and no failures.
`internal/git` also gains 19 passes from ADR 0301's new tests, for 80.

**After**, measured the same way:

| package | `-json` package elapsed | wall clock |
|---|---|---|
| `internal/e2e` | 6.4s | 7s |
| `internal/auto` | 22.0s | 23s |
| `internal/git` | 5.6s | 6s |

- These are the final numbers, with ADR 0301's changes in place. Each
  package ran on its own, one after another.
- `internal/auto`'s `-json` elapsed over three consecutive runs was 20.9s,
  22.3s and 22.2s. A plain `go test -count=1 ./internal/auto` took 22.0s,
  with a wall clock of 22.9s.
- One run of `internal/auto` now starts 2,038 git processes, counted with
  `GIT_TRACE`. With the test-file changes alone it started 4,184, and its
  three runs took 40.5s, 46.0s and 38.7s.
- Plain `go test -count=1 ./internal/e2e` took 6.3s and its goldens
  matched. With the test-file changes alone it took 9.2s, 9.0s and 8.0s.
- `CGO_ENABLED=1 go test -race -count=1 ./internal/e2e ./internal/git
  ./internal/auto` passes: 16.8s, 12.6s and 32.4s, run together.
- The other packages that import `internal/git` were run one by one after
  the change, and all passed: `adr`, `board`, `doctor`, `gc`, `journal`,
  `panel`, `planning`, `review`, `state`, `config`, `agents`, `cli`,
  `queue` and `runner`.
- The three packages run together with `go test -count=1 -p 4` all
  passed, in a wall clock of 27s (e2e 13.6s, git 8.1s, auto 24.5s).
- `go test -count=3 ./internal/e2e ./internal/git` also passed with
  `go test -count=1 ./internal/auto` running alongside it. That is three
  iterations of each, under heavier contention than the gate. Under that
  load `internal/auto` took 41.3s.
- The 13 scenarios share no resource. The only `--port` values are
  invalid ones (`70000`, `abc`) or `0`, in scenarios that exit before
  binding.
- After a run, no `kalfa-auto-template-*` directory is left in the temp
  directory. The `kalfa-git-template-*` directories that are there date
  from before this task and were not made by these runs.

**What made `internal/auto` fast.** With the test-file changes alone, it
stayed at about 39s. A test binary on this machine starts at most about
118 git processes per second, however many tests run at once. At that
rate, the run's 4,184 git processes are the whole 39s.
- Almost all of those processes come from `internal/git` functions that
  `internal/runner` and `internal/auto` call every round.
- ADR 0301 answers most of the read-only ones from the files, and saves
  one process per `CommitAll`.

## Consequences
- `internal/e2e` drops from 28s to about 7s, `internal/git` from 30s to
  about 6s, and `internal/auto` from 49s to about 22s. All three are under
  the 30s target. `internal/auto` gets there only with ADR 0301's
  production change.
- Up to `GOMAXPROCS` e2e scenarios now run at once. Each starts the real
  `kalfa` binary and node. A scenario whose output came to depend on timing
  or on another scenario would show up as an intermittent golden mismatch.
  If one does, that scenario should go back to sequential with a comment,
  and the golden should stay as it is.
- A new git test that uses `t.Setenv`, changes the working directory or
  swaps a package variable must stay sequential and say why. A new subtest
  that reuses its parent's repository must not call `t.Parallel()`.
- Every repository from `newRepo`, and every auto fixture, starts from the
  same template. Auto fixtures therefore share the seed commit's hash and
  author date. A test that needs two different seed commits must build one
  itself.
- Auto fixtures have git's automatic maintenance off. A test that needs it
  must build its own repository.
- `internal/auto`'s time follows the number of git processes it starts.
  A change to `internal/runner` or `internal/git` that adds git calls per
  round shows up directly in this package's time.
- The measurements depend on which git `PATH` finds first.
  - The shell these numbers were taken from finds `mingw64\bin\git.exe`
    first.
  - The machine-level `PATH` lists only `Git\cmd`, so its `git.exe` is
    the shim, which costs about 18ms more per process.
  - A gate that inherits only the machine `PATH` would therefore run
    `internal/auto` slower than the 22s recorded here. That comes from the
    machine's configuration, not from the tests.

## Alternatives considered
- **Inject more git configuration (`core.fsync none`, `gc.auto 0`,
  `core.fscache`) through `GIT_CONFIG_*`:** measured at 43.5s against 46.0s
  for the same tree, which is within the noise. Rejected: it would need a
  process-wide environment write for no measurable gain.
- **Raise or lower `-parallel`:** 48 gave 47.7s and 8 gave 54.0s. The
  package is saturated on process starts at the default of 16.
- **Put `mingw64\bin` first on `PATH` in `TestMain`:** a process-wide write
  that makes the tests run a different git from the one users run. Rejected.
- **Skip the index refresh after copying the auto template:** this would
  save one process per fixture. But any plumbing command that does not
  refresh would see the copied files as modified. Rejected, as in ADR 0299.
- **Templates for the e2e scenarios:** they would save two or three
  processes per scenario, and would break the line-for-line match with the
  generator that ADR 0283 depends on. Rejected.
- **Cut git calls in `internal/auto`'s own production code:** the auto
  package makes only a small share of the calls. Rejected. The calls it
  does make (`TopLevel`, `BranchExists`, `HeadSha`) became cheap through
  ADR 0301 without any change to `internal/auto`.
- **Record `internal/auto` as missing the target:** attempt 1 did this, and
  review rejected it.
