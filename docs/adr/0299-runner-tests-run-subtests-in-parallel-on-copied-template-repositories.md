# 0299. Run the runner tests' subtests in parallel, on copies of template repositories, with one shared fake CLI per provider

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
`go test -p 4 ./...` is a gate on every task. The task brief measured
`internal/runner` at 181s under that gate's contention. ADRs 0228 and 0293
had already made every top-level runner test parallel except the ones that
script the fake provider CLI. Inside each top-level test, though, the
subtests still ran one after another, and each built its repository from
scratch: `git init`, four `git config` calls, then a seed commit.

Measured on its own, on this machine:

- **Before:** `go test -count=1 -json ./internal/runner/` took 96.3s
  (wall clock 97.5s).
  - 205 test results: 204 passed, 1 skipped. The skip is a case the
    TypeScript also skips on win32, and it is unchanged.
  - The subtests' elapsed times summed to 869s. The parents that took
    longest were `TestReplanningLimits` (68s), `TestReplanningAfterABlock`
    (56s), `TestChainCostTheChainCeiling` (54s) and
    `TestArtifactsPerAttempt` (43s).

The 181s in the brief was measured under `-p 4` alongside other packages,
so it cannot be compared directly with these standalone numbers.

The questions were:
- which subtests can run in parallel;
- how to share seed repositories without one test seeing another's changes;
- whether the tests that use the fake CLI on `PATH` could stop calling
  `t.Setenv`.

ADRs 0297 (`internal/cli`) and 0298 (`internal/queue`) answered the first
two for their packages. This record follows them and extends ADR 0293 from
top-level tests to subtests. It does not supersede 0293.

## Decision
Only `internal/runner`'s test files change. Production code is not touched.

- **Every subtest calls `t.Parallel()`**, except the subtests of
  `TestProviderCodexFailures`. That is 134 `t.Run` sites, three of them in
  loops: 138 of the package's 145 subtests.
  - Before adding the calls, I audited every parent test. A parent declares
    only pure closures and read-only values before and between its
    `t.Run` calls: config maps, strings and gate definitions. No parent runs
    statements after its subtests. Every subtest makes its own repository
    with `newRunnerRepo`, `newWorktreeFixture` or `newProviderRepo`, so no
    subtest depends on a sibling's state. `config.Parse` has no write into
    the map it is given, and `-race` passes.
  - The loop-built subtests at `review_test.go` (churn and required) and
    `TestProviderHonoursResetWithinTheCap` rely on Go 1.22+ per-iteration
    loop variables. `go.mod` says `go 1.25`.
- **Two tests stay sequential, and a comment on each says why.**
  - `TestProviderStopsOnTheRealClaudeOAuthResultAndResumesTheSameRun` calls
    `fakeProvider`, which uses `t.Setenv`.
  - `TestProviderCodexFailures`, including its subtests, reaches
    `fakeProvider` through `codexFailureHarness`, and one of its subtests
    swaps `time.Local`.
  - The real invoker finds the CLI with `exec.LookPath` on the process
    `PATH`, and `internal/agents` has no seam for passing a `PATH` or an
    environment. Adding one would change production code in another
    package, which this task does not allow. So `PATH` stays process-wide.
- **`TestProviderStopsAtTheWaitLimitWithoutConsumingAnAttempt` becomes
  parallel.** ADR 0228 listed it among the tests that reach `fakeProvider`,
  but it does not reach it: it scripts the provider through its own
  `makeInvoker` stub and sets no environment. This corrects 0228's list.
  ADR 0293 counted three sequential tests; there are now two.
- **Three template repositories, each built once per test binary.**
  - `repoTemplate` in `helpers_test.go` builds each template lazily with
    `sync.Once`, in its own `os.MkdirTemp` directory. It is built lazily,
    not in `TestMain`, because `TestMain` also runs as the fake CLI.
  - Each is built with the same commands the fixtures used to run: `git
    init`, the test identity, `commit.gpgsign false`, `core.autocrlf false`,
    and a commit named `seed`.
  - The three templates are:
    - `runnerTemplate`: `seed.txt`, used by `newRunnerRepo`;
    - `worktreeTemplate`: `seed.txt` and `.gitignore`, used by
      `newWorktreeFixture`;
    - `providerTemplate`: one empty commit, used by `newProviderRepo`.
  - `copyTo` copies a template into the same path the fixture used before.
    That is `t.TempDir()` itself for the runner and provider repositories,
    and `<tmp>/kalfa wt/my repo` for the worktree fixture. It then runs
    `git update-index -q --refresh`, because the copied files have new
    timestamps and a stale stat cache could otherwise show up as a dirty
    tree.
  - `TestMain` removes the templates after `m.Run`, in the non-fake branch
    only.
  - The bare `initRepo` in `workspace_test.go`'s `UncommittedChanges` test is
    unchanged. It commits files of its own and is not on a slow path.
- **The templates set `maintenance.auto false`.** Otherwise every commit
  the runner makes starts a `git maintenance run --auto` child process.
  These cost one Windows process start each, and no test is about git's
  housekeeping. In one Codex subtest, this took the git process count from
  33 to 30.
- **One fake CLI directory per provider, shared by every test that scripts
  it.**
  - `fakeBinDir` installs the test binary as `claude`/`codex` once, under
    `sync.Once`, in its own temp directory, which `TestMain` removes.
  - `fakeProvider` still puts that directory first on `PATH` and sets the
    scripting variables through `t.Setenv`.
  - The installed file was already identical for every test, because what
    the fake prints comes from the environment. Before, each test copied the
    9.5MB test binary into a directory of its own. The measured saving is
    small: `TestProviderCodexFailures` went from 14.1s to 12.5s over its
    seven subtests, about 0.2s each and close to run-to-run noise.
  - `installBinary` now returns an error instead of taking a `*testing.T`.

No assertion was changed and no case was removed or skipped. The set of
test names in `before.json` and `after.json` is identical: 205 results,
the same 204 passes and the same single skip.

**After:**
- `go test -count=1 -json ./internal/runner/` took 67.7s, 71.4s and 69.2s
  over three runs. The first of them took 69.2s by wall clock, including
  the build; the other two were not timed.
- The longest parts now are the sequential `TestProviderCodexFailures`
  (10.7s, which no parallel test overlaps) and single slow subtests of about
  15s. Nearly all of their time is git and gate processes that the runner
  itself starts.
- `CGO_ENABLED=1 go test -race -count=1 ./internal/runner/` passes in 71.6s.
- Three copies of `go test -count=1 ./internal/runner/` run at the same
  time, standing in for the gate's `-p 4`, all passed, in 164–166s each.
- After a run, `git status --porcelain` shows only the edited test files,
  and no `kalfa-runner-*` directory is left in the temp directory.

## Consequences
- The package's standalone time drops from 96s to about 70s. The remaining
  time is mostly real process starts, so it is bounded by CPU count rather
  than by test structure. Up to `GOMAXPROCS` (16 here) runner subtests now
  run at once. Under `-p 4` they compete with the other packages' tests, so
  the gate gains less than the standalone numbers suggest.
- Copied repositories share the seed commit's hash, its author date and the
  template's default branch name. A future test that needs two repositories
  with different seed commits must build one itself.
- A new subtest must make its own repository and must not write the
  environment, the working directory, `time.Local` or any other
  process-wide value. If it does, it stays sequential and says why, as ADR
  0293 already requires.
- A test that needs git's automatic maintenance, or a repository made
  without these exact settings, must not use the templates.
- The two sequential provider tests still block every parallel test while
  they run, about 16s in total. Removing that cost needs a `PATH` or
  environment seam in `internal/agents`'s invoker. That is a production
  change for a later task to decide.

## Alternatives considered
- **Pass `PATH` through runner options, as the brief suggested where a seam
  exists:** no such seam exists. `providerHarness`'s `Options` carry no
  environment, and `internal/agents` calls `exec.LookPath` and
  `os.Getenv("PATH")` directly. Adding a seam would be an out-of-package
  production change, and only two short tests would gain from it.
- **Build the templates in `TestMain`:** this would cost every fake-CLI
  child process a git init. Lazy `sync.Once` builds only what the selected
  tests use.
- **Preserve timestamps when copying instead of refreshing the index:**
  this was not tried. One `update-index --refresh` per copy is simpler and
  needs no reasoning about which stat fields git compares on each platform.
- **Leave git maintenance on:** this costs one extra process per commit and
  buys no coverage. The runner's own behaviour, its commits, stashes and
  worktrees, is unchanged.
