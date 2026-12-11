# 0298. Run the queue engine tests' subtests in parallel, each on a copy of a template repository built once per goal list

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
`go test -p 4 ./...` is a gate on every task. Under that gate's contention
the task brief measured `internal/queue` at 274s, with
`TestKalfaAutoQueuePlanningResumeBudgetsGc` at 198s and `TestKalfaAutoQueue`
at 58s. On its own, on this machine, the package measured:

- **Before:** `go test -count=1 -json ./internal/queue/` took 94.1s.
  - `TestKalfaAutoQueuePlanningResumeBudgetsGc`: 50.3s, 11 direct subtests,
    13 cases counting the three of its gc group.
  - `TestKalfaAutoQueue`: 28.9s, 7 subtests.
  - `TestQueueReportJournalAndNotify`: 13.7s.
  - `TestPlanGoal`: 0.06s.

The time is real queue runs, each driving real autopilot chains and git
worktrees, and they ran one after another. Each subtest also built its
repository from scratch with nine git commands. No timer or poll interval
in the queue path is a meaningful share of a run, so no wait needed
shortening.

The questions were:
- which tests can run in parallel;
- how to share a seed repository between them without letting one test
  change another's.

T1 answered the same questions for `internal/cli` in ADR 0297. This record
follows that ADR's approach.

## Decision
Only `internal/queue`'s test files change. Production code is not touched.

- **`newQueueFixture` copies a template repository.**
  - `queueTemplateFor(goals)` keeps one template per goal list, in a map
    keyed by the joined goal texts and guarded by a mutex.
  - Each template is built once per test binary with `sync.Once`, in its own
    `os.MkdirTemp` directory with its path resolved through
    `runner.RealPath`. It is built with the commands the fixture used to
    run: `git init`, the test identity, `commit.gpgsign false`,
    `core.autocrlf false`, and one commit of `seed.txt` and
    `kalfa.queue.json`.
  - The template also records `HEAD`, the branch and the queue file's bytes.
    The fixture takes these from it instead of asking git again.
  - `copyTree`, the same function as in `internal/cli`'s tests, copies the
    template to `<root>/repo`, and `TestMain` removes the templates after
    `m.Run`.
  - There are two templates today: the engine tests' two-goal queue and the
    report tests' three-goal queue.
- **Every subtest of `TestKalfaAutoQueue` and
  `TestKalfaAutoQueuePlanningResumeBudgetsGc` calls `t.Parallel()`.** This
  includes the `with isolation.gc.auto` group and its three cases.
  - Each subtest has its own temp root, repository, stubs, output buffer and
    fixture mutex.
  - None of them writes the environment, the working directory or a package
    variable.
  - The queue lock, run locks and worktree roots all live under the
    fixture's own root.
  - The two top-level tests stay sequential, so their subtests overlap each
    other's only within one parent.
- **`TestQueueReportJournalAndNotify` stays sequential**, and a comment says
  why: `newReportFixture` sets the notify hook's inbox with `t.Setenv`, which
  changes the whole process's environment, and Go panics on it in a
  parallel test.
- **`TestPlanGoal` is unchanged**, because it takes 0.06s.

No assertion was changed, and no case was removed or skipped.

**After:**
- `go test -count=1 -json ./internal/queue/` took 35.7s, 36.6s and 37.3s
  over three runs.
- In the first of those runs, `TestKalfaAutoQueuePlanningResumeBudgetsGc`'s
  longest subtest took 12.8s and `TestKalfaAutoQueue`'s 8.4s. Both parents
  now last about as long as their longest subtest. The report test, which is
  still sequential, took 13.3s.
- `CGO_ENABLED=1 go test -race -count=1 ./internal/queue/` passes in 53.9s.
- Three copies of the package's test binary run at the same time, standing
  in for the gate's `-p 4`, all passed.

## Consequences
- The package is about 2.6 times as fast on its own: 94s became about 36s.
  The two named tests went from 79s together to about 21s. The sequential
  report test (13s) is now the largest single share.
- Each subtest takes somewhat longer than before (10.7s became 12.8s for the
  longest), because the subtests compete for the CPU and for git. Under the
  gate's `-p 4` the package's subtests also compete with other packages.
- Every fixture built from one goal list starts at the same commit. That is
  safe because each copy is a separate repository. A test must never run
  git or write files in the template directory. The template is reached
  only through `queueTemplateFor`, and only as a copy source.
- `f.queueBytes` is one slice shared by every fixture of a goal list. It is
  only read, by `expectCheckoutUntouched`. A test that changes it in place
  would change it for all of them.
- `copyTree` and the template code repeat what `internal/cli`'s tests have.
  Test helpers in `_test.go` files cannot be shared between packages, and a
  shared test-helper package is outside this task's scope.
- A new subtest of either engine test must not call `t.Setenv`, `os.Chdir`
  or assign a package variable. If it needs one of those, it belongs in a
  sequential top-level test, as the report tests are.

## Alternatives considered
- **Mark the two engine tests themselves `t.Parallel()`** so that they
  overlap each other as well. Parallel top-level tests start only after
  every sequential one, so the `t.Setenv` report tests would still never
  overlap them. That would save at most about 8s, and the package is
  already well under 90s. Rejected, to keep the change to what was needed.
- **Make the report tests parallel** by giving each one's hook its inbox
  some other way than the environment, for example through the notify
  command line. That changes how the hook under test is configured, for
  13s. Rejected.
- **Shorten timeouts or polls.** The queue engine has no poll in the path
  these tests take. The autopilot's 100ms stop poll is a constant in
  `internal/auto`, outside this task's package. Not needed.
- **Keep `git init` per test and only add `t.Parallel()`.** This works too,
  but each fixture would pay nine git process starts. That costs most on
  Windows and under contention, and it is the cost the brief names.
