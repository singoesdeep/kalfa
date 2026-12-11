# 0297. Run TestAutoCLI's subtests in parallel, routing the agent stub by checkout, and copy template repositories instead of running git init

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
`go test -p 4 ./...` is a gate on every task. The task brief measured
`internal/cli` at 309s inside that gate run, with `TestAutoCLI` alone at 216s.
On its own, on this machine, the package measured:

- **Before:** `go test -count=1 -json ./internal/cli/` took 157.7s for the
  package. `TestAutoCLI` took 85.8s, and the other 52 top-level tests 71.6s
  between them, all run one after another.

`TestAutoCLI` was slow because of its structure, not because of timers. It
has 17 direct subtests, 25 cases counting the table cases, that drive the real autopilot through `cli.Run` with git
worktrees, and they ran one at a time. Each subtest also built its repository
from scratch: `git init`, four `git config` calls, `git add` and a commit.
The autopilot's own waits are 100ms polls (`auto.AutoStopPollMs`), so
shortening them would gain almost nothing.

The subtests could not simply call `t.Parallel()`, because of the agent stub.
Every subtest stubbed its agents by assigning the package-level seam
`newRunInvoker` (ADR 0264). ADR 0264 recorded the result: tests that set the
variable cannot run in parallel. Two choices were open:

- how to give each parallel subtest its own stub behind one package-level
  seam;
- whether the seam itself, which is production code, had to change.

## Decision
All changes are in `internal/cli`'s test files. Production code is not
touched, and `newRunInvoker` keeps the meaning ADR 0264 gave it.

- **Stubs are routed by checkout.** `routeRunInvokers(t)` sets
  `newRunInvoker` once, to a router, and resets it to nil in `t.Cleanup`.
  The router looks up the stub registered for `run.Cwd` in a `sync.Map`
  (`autoStubs`). The key is `filepath.Clean(cwd)`, lower-cased on Windows.
  `f.stubAgents`, `f.fakeAgents` and `f.blockingAgents` are now fixture
  methods that register the fixture's stub under its own checkout, and the
  fixture's cleanup removes the entry. A run in a checkout with no stub
  panics and names the checkout, so it never reaches a real provider.
- **Only a sequential top-level test sets the seam.** `TestAutoCLI` and
  `TestAutoSignal` call `routeRunInvokers` and stay sequential themselves,
  each with a comment saying why. This is safe for two reasons:
  - Parallel subtests start only after the parent's body returns, and the
    parent's cleanup runs only after they have all finished.
  - No other top-level test runs while a sequential one is running.

  So the write never overlaps a read. `newAutoFixture` fails if the seam is
  not set.
- **Every `TestAutoCLI` subtest calls `t.Parallel()`**, including the nested
  table cases. Each subtest has its own repository, stub, stdout and stderr
  buffers. None of them writes the environment, the working directory or any
  package variable. `kalfa stop` works through files in the checkout's
  `.kalfa/`. It signals no process, because the lock owner is an autopilot
  in the same process.
- **Repositories are copied from templates.** Each template is built once
  per test binary with `sync.Once`, in its own `os.MkdirTemp` directory, and
  `TestMain` removes it after `m.Run`. Fixtures copy the template with
  `copyTree`. There are two templates:
  - `initTemplateRepo` holds `git init` and the test identity, with no
    commit. `runRepo` in `run_test.go` copies it instead of running five git
    commands.
  - `autoTemplateRepo` is `initTemplateRepo` plus the committed
    `kalfa.plan.json` and `kalfa.yaml` seed. `newAutoFixture` copies it.

  Every copy starts from the same commit, which is safe because each copy is
  a separate repository.
- **`until`'s give-up bound rises from 400 checks to 2400.** Checks stay
  25ms apart, so the bound goes from 10s to 60s. With the subtests running
  in parallel, the terminal-notification case's whole auto run can take
  longer than 10s, more so under `-race` or the gate's `-p 4`. The bound
  only decides how long a failing test waits. No condition changed.
- **These tests stay sequential:**
  - The `TestRun*` tests that script the fake claude through `t.Setenv`
    (ADR 0260). Go panics on `t.Setenv` in a parallel test.
  - `TestRunSignals` and `TestRunSIGTERMStopsGracefully`, which swap
    `exitProcess`.
  - The plan and spec tests, which swap `newPlannerInvoker`.
  - `TestAutoSignal`, which writes `newRunInvoker`.

No assertion was changed, and no case was removed or skipped.

**After:** `go test -count=1 -json ./internal/cli/` took 80.5s, 74.6s,
78.6s and 77.0s over four runs. `TestAutoCLI` takes 14.9s from start to
end. `CGO_ENABLED=1 go test -race -count=1 ./internal/cli/` passes in
112.6s.

## Consequences
- The package is about twice as fast on its own: 158s became about 77s.
  `TestAutoCLI` went from 86s to 15s.
- About 60s of the remaining time is sequential top-level tests. Of that,
  10.6s is `TestQueueCommand`'s "queue lock" case, which waits out
  `state.QueueLockTimeout` in real time. Its seam (`queueLockTimeout`) is
  unexported in `internal/state`, and this task changed only
  `internal/cli`.
- A new auto test must call `newAutoFixture` under a top-level test that
  called `routeRunInvokers`, and must stub agents through the fixture
  methods. Assigning `newRunInvoker` directly in a parallel subtest is a
  data race, which `-race` reports.
- `routeRunInvokers` must never be called from a test that has called
  `t.Parallel()`, nor from a subtest. Nothing but a comment enforces this.
- A test that changes the template's state outside its own copy, for
  example with `git -C <template>`, would leak into every later fixture.
  The template paths are reached only through the two getters, which tests
  use only as a copy source.
- The copied `.git/index` carries the template's file stat data. Git
  refreshes it on the next status, and the preflight warnings test, which
  checks the exact uncommitted-file list, passes.
- ADR 0264's statement that no `internal/cli` test calls `t.Parallel` no
  longer holds. Its decision does: the seam, nil in production, set by a
  test and reset in `t.Cleanup`.

## Alternatives considered
- **Make `TestAutoCLI` itself `t.Parallel()`**, with `TestQueueCommand`, so
  that the queue-lock wait overlaps it. If `routeRunInvokers` ran before
  `t.Parallel()`, the seam would stay set while the sequential `TestRun*`
  tests run, sending their fake-claude runs into the router. If it ran
  after, the result would be correct, but only while no other parallel
  top-level test starts `kalfa run` or `kalfa auto`. A test that writes a
  package variable would then run beside others with only a comment
  guarding it, against the brief's rule that such tests stay sequential.
  The gain, about 10s, was not needed to meet the 90s bar. Rejected.
- **Add a per-`Env` invoker field to production code** in place of the
  package variable. This would be cleaner for parallel tests, but it changes
  the production `Env` and ADR 0264's seam for a test-only need, and routing
  by checkout already isolates the stubs.
- **Shorten the autopilot's poll intervals.** These are constants in
  `internal/auto`, outside this task's package, and at 100ms they are not
  where the time goes.
- **Limit the number of fixtures running at once with a semaphore.** This
  was not needed. Four runs and a `-race` run passed at the default
  `-parallel` (GOMAXPROCS), and so did three copies of the package's test
  binary run at once, standing in for the gate's `-p 4`. The widened `until`
  bound covers slower machines.
