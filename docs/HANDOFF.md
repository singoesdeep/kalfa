# Handing off a night's work, and surviving a dead process

`kalfa auto` and `kalfa auto --queue` (docs/AUTOPILOT.md, docs/QUEUE.md) keep
working without anyone. Two things still need a person, every time:

1. **The morning hand-off.** The work ends on a stack of `kalfa/<run-id>`
   branches. Every round of this repository's own development was finished by
   hand the same way: take the final branch, delete the run's bookkeeping
   files (`TASKS.md`, `BLOCKED.md`) that do not belong in the product, run the
   gates again on exactly what will be merged, write a pull request
   description from the report, push, open the pull request.
2. **A process that died.** On 2026-12-06 the machine crashed in the night.
   The chain's state said it was running, its lock named a pid that no longer
   existed, and nothing happened until a person typed `kalfa auto --resume`
   the next afternoon.

This spec closes both. Neither part may weaken what README's *Safety* section
promises by default.

## Ground rules

- No new dependencies. Go, the existing modules.
- Old state and old configs keep loading; every new setting is optional and
  off by default.
- **Without configuration Kalfa still never touches a remote.** Pushing and
  opening a pull request happen only when `kalfa.yaml` says so, and then only
  for the delivery branch Kalfa itself created: never forced, never another
  branch, never a merge, never auto-merge.
- Every new command has `--help`, a README command-table row, and tests;
  `tests/operator-docs.test.ts` keeps passing.
- Tests never reach a network: a remote is a local bare repository, `gh` is a
  stub script put first on `PATH`.

## H1. `kalfa deliver`

```
kalfa deliver [--chain <id> | --queue <id> | --run <id>] [--base <ref>] [--push] [--pr] [--json]
```

Without an id it takes the latest chain or queue (the latest run when there is
neither). It refuses while that chain, queue or run is live.

1. **Delivery branch.** Cut `kalfa/<id>-delivery` from the final branch (for a
   queue, the last goal's final branch). An existing delivery branch is
   reused only if the final branch is its ancestor; otherwise it is refused
   with how to remove it. Nothing is ever forced.
2. **Strip the bookkeeping.** In a fresh worktree of that branch, remove the
   files a run writes about itself that are not product: the ones the runner
   writes (`TASKS.md`, `BLOCKED.md`; collect the list from the code that
   writes them into one exported constant and use it in both places). Decision
   records, the findings ledger and the plan stay: they are the project's
   record. If anything was removed, commit it as `kalfa: prepare delivery of
   <id>`.
3. **Gates on what will be merged.** Run `isolation.setup` and then every
   gate in that worktree, exactly as a run does, with their output kept under
   `.kalfa/deliveries/<id>/gates/`. A failing required gate ends the delivery
   with `gates failed`, and nothing is pushed.
4. **Description.** Write `.kalfa/deliveries/<id>/PR.md`: a title line (the
   goal, or the plan's first task's title with the run id), then what was
   done (tasks done per round or goal), what is open (blocked tasks, open
   findings by severity with their ids), the decision records added (number
   and title), the tests and checks that were modified (from the run state,
   the same list `kalfa status` shows), cost, and the gate results from step
   3. It is generated from state and the reports, never by an agent.
5. **Print the hand-off**: the branch, the base (`--base`, else the branch
   the first round started from), `git diff --stat <base>...<branch>`, the
   path of PR.md, and the commands to merge it by hand.

`.kalfa/deliveries/<id>.json` records the branch, base, head SHA, gate
results, and (H2) push and pull-request results, written atomically.
`kalfa status` mentions an existing delivery for the chain it shows.

Tests against a real temporary repository with stubbed agents: a finished
chain delivers a branch without `TASKS.md`/`BLOCKED.md` whose tree otherwise
equals the final branch; a failing gate stops it; a live chain is refused;
re-delivering reuses the branch; PR.md lists open findings and modified
tests; the user's checkout and every `kalfa/<run-id>` branch are untouched.

## H2. Publishing a delivery, only when asked

```yaml
delivery:
  remote: origin            # default origin
  push: false               # push the delivery branch
  pull_request: none        # none | draft | ready  (needs push: true and gh on PATH)
  auto: false               # deliver when a chain or queue ends (H1, then this)
```

- `--push` / `--pr` on the command line do the same for one delivery, and
  still need the remote to exist.
- Push: `git push <remote> <delivery-branch>:<delivery-branch>`, never with
  `--force` or `+`. If the remote branch exists and is not an ancestor of the
  local one, refuse with `remote branch diverged`.
- Pull request: `gh pr create --head <branch> --base <base> --title <title>
  --body-file PR.md` (`--draft` for draft). If `gh pr view <branch>` finds
  one already, update its body with `gh pr edit` instead. Never `gh pr
  merge`, never auto-merge.
- With `delivery.auto: true`, `kalfa auto` and `kalfa auto --queue` deliver at
  the end when the end reason counts as done (`converged`, `max_rounds`,
  `stalled`, `cost`), push and open the pull request only if configured, add
  the result to the report, and journal `delivery` (branch, gates,
  pushed, pr url or error). A delivery failure never changes the chain's end
  reason.
- `notify.command` gets the pull-request URL as `KALFA_PR_URL` when there is
  one.
- `kalfa doctor` reports the delivery settings and, when `pull_request` is
  set, whether `gh` is on PATH and `gh auth status` succeeds.
- README *Safety* says exactly what changes when `delivery.push` is set, and
  `kalfa init` writes the block commented out.
- Tests: with a bare repository as `origin` the branch is pushed and its
  remote SHA matches; a diverged remote branch is refused and nothing is
  forced; with the stub `gh` the create and edit calls carry the right
  arguments and no merge call is ever made; with everything off nothing
  touches the remote.

## H3. Surviving a dead process

- **(Fixed in Go, 2026-12-13.) Recognising a crash.** A chain or queue whose state is not `ended` while
  no live process holds its lock (the pid in the lock is dead, or there is
  no lock) is `crashed`. `kalfa status` says so (`chain <id> stopped without
  ending (process gone); resume with kalfa auto --resume`) instead of
  showing it as running, and the panel shows the same.
- **(Fixed in Go, 2026-12-12.) A provider outage is resumable.** Today a chain that ends
  `provider_unavailable` is final: `kalfa auto --resume` refuses it
  (`already ended`), and the README sends the user to `kalfa run --run-id`,
  which finishes the round but abandons the chain's follow-up rounds. On
  2026-12-07 a codex outage of several hours ended a fresh 18-task chain after
  3 tasks exactly this way. `provider_unavailable` becomes resumable like
  `interrupted`: the chain keeps `lastStop: provider_unavailable` instead of
  `endReason`, and `--resume` resumes the round's run (its pending tasks)
  and then the loop. The report and exit code stay as they are. Test: a
  chain stopped by a fatal provider failure resumes, finishes the round and
  runs its follow-up.
- **(Fixed in Go, 2026-12-12.) The outage's cause line.** In that outage every wait printed one line of
  codex's stderr, `ERROR rmcp::transport::worker: ... (https://chatgpt.com/backend-api/ps/mcp)`:
  a log line from an MCP client inside codex, not necessarily why the call
  failed. Prefer codex's own final error (the last `ERROR` that is not from
  `rmcp`, or the exit status) when one exists, and keep the full stderr in
  the attempt's artifacts. Test with recorded stderr from both shapes.
- **(Fixed in Go, 2026-12-13.) `kalfa auto --resume --if-needed`** resumes the latest chain or queue if
  it crashed or stopped `interrupted` or `provider_unavailable`, and otherwise
  exits 0 printing why there is nothing to resume. It journals
  `auto_recovered` with what it found.
- **(Fixed in Go, 2026-12-13.) `kalfa service install|uninstall|status`** registers a per-user job that
  runs `kalfa auto --resume --if-needed` in this repository at logon (and, on
  Windows, on resume from hibernation if the scheduler allows it without
  administrator rights): `schtasks` on Windows, a `systemd --user` unit on
  Linux, a LaunchAgent on macOS. The job's output goes to
  `.kalfa/service.log`. The name includes a short hash of the repository
  path so several repositories can each have one. `install` prints exactly
  what it registered; `uninstall` removes only what `install` made;
  `status` shows whether it is registered and its last result. It never
  needs administrator rights; where it would, it says so and does nothing.
- Tests: crash detection with a dead pid and with no lock; `--if-needed` in
  each state; for each platform the exact command or unit file `install`
  would create, with the system tool stubbed so nothing is registered for
  real.

## H3b. Gaps found running the Go port queue (2026-12-08)

- **(Fixed in Go, 2026-12-13.) A goal with blocked tasks counts as done.** Chain 20261208-151318 (goal
  G1) ended `converged` after round 0 with 5 tasks done, 1 blocked and 6
  skipped behind it, because follow-up rounds only act on findings. The queue
  marked G1 `done` and planned G2 on the incomplete branch. A chain whose
  last round left blocked or skipped tasks must not end `converged`: the
  follow-up round retries the blocked tasks (with the block reason in the
  prompt) and the skipped ones behind them, and if they stay blocked the
  chain ends `stalled` and the queue stops instead of stacking the next goal
  on it.
- **(Fixed in Go, 2026-12-13.) The reviewer gets only what the builder left.** The task ceiling was
  $12; a builder spent $8.66 and the reviewer was stopped by
  `--max-budget-usd` on what remained, which blocked the task although the
  gates passed. A review that cannot run for budget reasons must not cost
  the work: reserve a review share of the task ceiling before the builder
  starts, or give the review its own ceiling.
- **(Fixed in Go, 2026-12-12.) An internet outage fails the goal.** On 2026-12-10 DNS failed for about
  three hours (`ENOTFOUND`); the provider wait gave up, the chain ended
  `provider_unavailable`, the queue marked G5 `failed` with 10 of 19 tasks
  done, and only `kalfa run --run-id <id> --plan <plan>` could continue it
  (H3's resumable `provider_unavailable` covers this; the queue must keep
  such a goal `running`, not `failed`, so `kalfa auto --queue --resume`
  picks it up).
- **(Fixed in Go, 2026-12-11.) `kalfa status` cannot read a queue goal's plan.** It prefers the chain's
  `planPath`, which for a queue goal is inside the planning worktree the
  queue removed after planning, so status fails with `could not be read —
  pass --plan` and `--plan` does not help. Read the plan from the plan
  commit (`kalfa: plan goal <id>`) instead.
- **(Fixed in Go, 2026-12-11.) `kalfa queue list` shows the file, not the queue.** While a queue runs,
  its goals live in `.kalfa/queue/<id>.json`; `queue list` reads
  `kalfa.queue.json` and shows every goal `pending`. It should show the
  running queue's goals when there is one.
- **(Fixed in Go, 2026-12-13.) `kalfa auto` cannot leave an interrupted run behind.** After a reboot
  killed the last task of a cleanup run (2026-12-11), `kalfa auto` with a new
  plan refused: "run … is unfinished; resume it before starting a chain".
  `kalfa run` has `--new` for this; `kalfa auto` needs it too, and the
  interrupted run should be marked abandoned in its run record.

- **(Fixed in Go, 2026-12-13.) A cached `go test` can pass a gate on stale results.** The cutover run's
  T4 changed the skill text `kalfa init` writes, and its go-test gate passed
  while `internal/e2e` would have failed: that package builds the kalfa
  binary at run time, so `go test` does not see changes to the binary's
  sources and replays the cached pass. Make `internal/e2e` declare its
  inputs to the test cache (read the module's Go sources and testdata in
  the test), or run it with `-count=1` in the gate.

## H3c. Parallel lanes must not overload the machine (2026-12-09)

With `parallel: 3` during goal G4 the machine crashed (bugcheck 0x116,
STATUS_INSUFFICIENT_RESOURCES). A process listing a builder took minutes
before showed 3 vitest runs with 45 workers and 3 `go test ./...` at once on
16 logical cores and 16 GB; tests that take 1s took 15-64s. What Kalfa did
wrong, beyond the hardware:

- **(Built in Go, 2026-12-12; live since the lane host was ported, 2026-12-13, ADR 0313.) No coordination across lanes.** Every lane runs every gate whenever it
  is ready, and each test runner sizes itself to the whole machine. Gates
  that are marked heavy (or all gates, by default) take a repository-wide
  slot: at most `policy.gate_slots` (default 1) lanes run gates at once,
  the others wait (the wait is shown, not counted against the gate timeout).
  Gates and agents get `KALFA_LANES` and a CPU share in the environment
  (`GOMAXPROCS`, `GOFLAGS=-p=<n>`, `VITEST_MAX_WORKERS` when unset) of
  cores / parallel.
- **(Fixed in Go, 2026-12-12.) Processes outlive their attempt.** A builder's background commands
  (claude's `run_in_background`, `npm test > file &`) kept running after the
  attempt ended normally; Kalfa kills the process tree only on timeout or
  abort, and an orphan is no longer in the tree. Every agent and gate runs in
  a Windows job object (kill-on-close) or its own process group on POSIX, and
  the whole group is killed when the attempt ends, however it ends; a test
  starts a background child and checks it is gone afterwards.
- **(Fixed in Go, 2026-12-12.) Builders bypass the gates.** Builders ran the full suites themselves,
  in the background, polling with `until grep` loops. In parallel mode the
  task prompt says: run the tests of what you changed; Kalfa runs the full
  gates after you.
- **(Fixed in Go, 2026-12-12.) Builders started the user's MCP servers** (`npx rea-agents mcp` per
  attempt). The default builder gets `strict_mcp_config: true` like the
  reviewer.
- **(Fixed in Go, 2026-12-12.) Load-sensitive tests feed back.** Under load a timing-dependent vitest
  case failed, the builder chased it, timed out, and the retry added load.
  A gate failure while the machine was saturated (load above a threshold
  during the gate) is reported as such in the retry prompt.

- **(Fixed in Go, 2026-12-12.) A kill can miss a process that is being created (seen 2026-12-11).**
  On Windows a command runs under cmd.exe and `process.KillTree` runs
  `taskkill /PID <cmd> /T /F`, which snapshots the tree and then kills it. A
  kill that lands while cmd.exe is still creating its child (a timeout or
  cancel early in a probe, a gate or an agent, likelier under load) kills
  cmd.exe and orphans the child, which then runs to its end. Reproduced with
  the `kalfa doctor` probe tests: the fake `node.exe` survived the kill. The
  job object above closes it: assign the process to a job with
  KILL_ON_JOB_CLOSE before it can create children (start it suspended), and
  terminate the job instead of walking the tree.
- **(Built in Go, 2026-12-12; live since the lane host was ported, 2026-12-13, ADR 0314.) Lanes start without looking at the machine.** A new lane (and a heavy
  gate) is admitted only while free memory stays above
  `policy.min_free_memory_mb` (default: 25% of RAM) and the CPU is not
  saturated; otherwise it waits, and the wait is shown in `kalfa status`
  and the journal. `parallel` is a ceiling, not a promise.

Done means (still open): this repository's own Go suite runs with
`parallel: 3` for a full goal on the 16 GB development machine without a
gate timeout, a builder timeout or a crash, and peak memory stays under 80%
(sampled into the run's artifacts). Only then does this repository go back
above `parallel: 1`.

The gate slot, the CPU share and lane admission are built in Go, and the lane
host that uses them was ported on 2026-12-13: `parallel` above 1 runs again
(ADR 0313, ADR 0314, ADR 0326, ADR 0327). The acceptance run above has not
been done. A person does it on the real machine after the lanes goal, and
until then this repository's kalfa.yaml stays at `parallel: 1`.

- **(Implemented in Go, 2026-12-13, ADR 0325-0328.) The lane host.** Parallel
  lanes are ported to the Go runner: `policy.parallel` above 1 runs
  independent tasks at once, each in its own worktree, and lands them on the
  run branch one at a time. Every lane shares the run's gate slots and
  admission.
- **(Confirmed with tests, 2026-12-13, ADR 0329.) Lanes in status.**
  `kalfa status` lists every running lane with its worktree. While the run is
  live it also lists the lanes waiting for a gate slot or for the machine. The
  panel serves the same run as live, with each lane's record, and serves the
  waits through its described journal. `kalfa validate` prints the parallel
  schedule for `parallel` above 1, with the gate slots and the CPU share.

Tests: the gate slot serialises gates of two lanes (stubbed gates that record
their start and end); the CPU share reaches the gate's environment; a
builder stub that leaves a background child behind has it killed when its
attempt ends normally, on Windows and POSIX.

- **(Fixed in Go, 2026-12-19, M1 and M2, ADR 0331, ADR 0333.) Two Kalfa
  processes on one machine (2026-12-14).** The development machine froze
  (black screen, stuttering mouse, then a forced power-off) while two Kalfa
  processes in two repositories each ran a full Go test suite gate at once:
  this repository's acceptance run (one lane, `go test -p 4`) and the user's
  own queue in another repository (`parallel: 1`, `go test ./...` with no CPU
  limit). Memory was at 92-94%. The gate slots (ADR 0312) and the machine
  admission (ADR 0314) lived inside one process, and at `parallel: 1` neither
  applied, so the two processes never saw each other.
  M1: every heavy gate, at any parallel, takes one of
  `policy.machine_gate_slots` (default 1) machine-wide slots, an OS file lock
  in the user's cache directory shared by every Kalfa process of the user; a
  waiter is journalled and shown with who holds the slot.
  M2: at `parallel: 1` a heavy gate also waits for the machine before it
  takes the slots, while free memory is below `policy.min_free_memory_mb`
  (default 25% of RAM) or the CPU is busier than `policy.max_cpu_busy`,
  re-reading every 5 seconds, journalled and shown like a lane's wait. One run
  cannot free memory others use, so the wait is bounded by
  `policy.gate_load_wait_max_ms` (default 30 minutes): the gate then starts
  anyway, and the journal, the attempt's gate record and a
  `gates/<name>.load.txt` artifact say it started under load. With lanes, ADR
  0314's rule stays: when every running lane waits, a gate goes.

## H4. Documentation

A README section "In the morning: taking the work" after the autopilot and
queue sections (`kalfa deliver`, what it strips and why, the delivery
settings and what they change in *Safety*), and "If the machine dies" (crash
detection, `--if-needed`, `kalfa service`). Command-table rows for `deliver`
and `service`. *Known limitations* gets: a delivery is checked by the gates
on this machine, not by the remote's CI.

## Non-goals

- Merging anything, waiting for remote CI, enabling auto-merge.
- Publishing packages (`npm publish`) or creating releases.
- Hosting providers other than GitHub for pull requests (push works with any
  remote).
- A long-running daemon. The service only starts `kalfa auto --resume
  --if-needed` and exits with it.
