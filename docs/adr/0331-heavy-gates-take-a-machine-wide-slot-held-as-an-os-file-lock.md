# 0331. Heavy gates take a machine-wide slot, held as an OS file lock in the user cache directory, at any parallel

- **Status:** accepted
- **Task:** M1
- **Reversal cost:** moderate

## Context
On 2026-12-14 the machine froze while two Kalfa processes in two
repositories each ran a full `go test` gate at once. The gate slots of ADR
0312 and the admission of ADR 0314 live inside one process, and at
`parallel: 1` neither applies, so two processes never see each other. ADR
0312 rejected a lock file for slots because "the run lock already rules out a
second run"; that holds for one repository, not for the machine.

The task fixed the mechanism (OS file locks on `slot-<i>.lock` under
`os.UserCacheDir()/kalfa/gate-slots`, `LockFileEx`/`flock`, a JSON holder
record, run slot before machine slot, admission first). Left open:

- the shape of the journal events (a flag on `gate_slot_wait` or a new kind);
- how a waiter waits (blocking lock or polling);
- what happens to a Kalfa started *inside* a heavy gate (this repository's own
  acceptance gate runs test suites that run Kalfa), which would otherwise wait
  forever for the slot its parent holds;
- how the test suites, which run Kalfa in process and as a binary, keep off
  the real per-user directory;
- what happens when the slot directory cannot be used.

## Decision
**Lock layer (`internal/process/gateslot*.go`).** `MachineGateSlots{Dir, N,
Retry}`. `TryAcquire(holder)` creates `Dir`, then tries `slot-0.lock` …
`slot-<N-1>.lock` in order: `os.OpenFile` (not inheritable by children), then
`LockFileEx(EXCLUSIVE|FAIL_IMMEDIATELY)` on byte 0 on Windows (procs on the
existing `kernel32` handle, no x/sys, as ADR 0311), `flock(LOCK_EX|LOCK_NB)`
elsewhere (`!windows`, as `group_other.go`). The first lock taken wins; the
file stays open while held. The holder record `{pid, repo, runId, taskId,
gate, startedAt}` is written to `slot-<i>.json` (a separate file, because a
Windows byte-range lock blocks reads through other handles) and removed on
release. The record is best effort: it may be missing, half-written or left
from a dead holder, and nothing decides anything on it — liveness is the lock
alone. `Acquire(ctx, holder, onWait)` tries at once and reports nothing when a
slot is free; otherwise calls `onWait(Holders())` once and retries every
`Retry` (default 1 s) until it gets one or ctx ends. An error not caused by
another holder (all slots failed to open or lock) is returned at once.

**Config.** `policy.machine_gate_slots` is `*int` ≥ 0, `omitempty`, read
through `Policy.MachineSlots()` (default 1). No config golden changes. The
`kalfa init` template gained five comment lines, so
`testdata/parity/init/config-*.yaml` and `testdata/parity/e2e/init-validate`
were updated deliberately. `kalfa validate` output is unchanged.

**Who takes one.** `gates.Lane` gained `Machine`, `Holder`, `OnMachineWait`
and `OnMachineAcquired`. `Lane.acquire` for a heavy gate: at parallel > 1,
admission (ADR 0314), then the run's slot (ADR 0312); then, at any parallel,
the machine slot when `Machine` is non-nil. Release is in reverse. A ctx that
ends during the machine wait gives the run slot back and aborts the gate
("waited for a machine-wide gate slot"), like the other waits. When the slot
directory is broken the gate runs without a machine slot rather than holding
the run. This amends ADR 0312's "a lane with parallel ≤ 1 takes nothing" for
the machine slot only. Setup commands (`RunGate`, zero `Lane`) stay exempt.

**Nesting.** A gate holding a machine slot gets
`KALFA_IN_GATE_SLOT=<lock path>` in its environment.
`process.NewMachineGateSlots(n)` returns nil (no slots) when `n == 0`, when
`KALFA_IN_GATE_SLOT` is set, or when there is no cache directory.
`KALFA_GATE_SLOT_DIR` overrides the directory.

**Wiring.** `runner.Options.MachineGateSlots` (nil takes none, as runner tests
leave it). `kalfa run` and the autopilot pass
`process.NewMachineGateSlots(cfg.Policy.MachineSlots())`. The holder's `repo`
is `Options.Cwd` (the repository, not the worktree).

**Journal and status.** New kinds, not a flag: `machine_slot_wait {taskId,
attempt, phase, name, slots, heldBy, holders}` and `machine_slot_acquired
{taskId, attempt, phase, name, waitedMs, acquired}`. `heldBy` is the holders
described ("gate test of task T1 in C:\repo (run R, pid 1)"; "an unknown
holder" without a record). `journal.Describe` words both;
`journal.MachineSlotWaits` folds the open ones; `kalfa status` for a live
run lists them under "waiting for a machine-wide gate slot
(policy.machine_gate_slots):". The panel shows them through its described
journal, as ADR 0329 decided for the other waits.

**Tests.** The TestMains of `cli`, `auto`, `queue` and `panel`, and the e2e
scenario environment, set `KALFA_IN_GATE_SLOT=test`, so no test run touches
the real per-user directory or waits on a real Kalfa run. The feature's own
tests use temporary directories: two re-executed `gates` test binaries
contending for one slot (an `O_EXCL` marker made by the gate itself proves no
overlap), a killed holder in `process`, a whole parallel-1 run in `runner`.

## Consequences
- Two Kalfa processes of one user now run at most `machine_gate_slots`
  heavy gates at once, at any parallel. A long gate in one repository holds
  every other repository's gates; that is the point, but it shows up as
  waiting.
- Polling is not FIFO: whichever waiter retries first after a release wins,
  so a waiter can be passed over several times. With the default retry of one
  second a free slot can sit idle up to a second.
- Each process reads its own `machine_gate_slots`. Processes with different
  values see different bounds: one with 2 can take slot-1 while one with 1
  only ever uses slot-0.
- The named holder can be stale (a holder that died just before a new one
  wrote its record) or missing; it is a message, not a fact. It is the holder
  at the start of the wait and is not re-journalled if the holder changes.
- A Kalfa run inside a heavy gate takes no slot, so a test suite that starts
  many Kalfa runs counts as one gate. A Kalfa started by a builder agent (not
  a gate) does take slots.
- Agents are not covered: a builder running `go test` itself takes no slot.
  ADR 0315's targeted-tests prompt applies only to parallel runs.
- A slot directory that cannot be used silently disables the bound.
- Stale `slot-<i>.json` files may linger after a crash; they are harmless and
  overwritten by the next holder.

## Alternatives considered
- **A `machine: true` flag on `gate_slot_wait`.** `SlotWaits` keys waits by
  task, attempt and gate, so one gate waiting for both slots in turn would
  collide; existing status tests and describe text would change. Rejected for
  new kinds.
- **Blocking `flock` / `LockFileEx` without FAIL_IMMEDIATELY in a goroutine.**
  Cancelling a blocked lock call needs closing the handle under it or an
  extra thread per wait, and the two OSes differ. Rejected for polling.
- **Pid files with liveness checks.** Exactly the stale-lock problems ADR
  0312 named; pids are reused. Rejected for OS locks.
- **A per-test temporary `KALFA_GATE_SLOT_DIR` in the test mains.** Parallel
  subtests in one package would then contend for real and add wait events to
  exact-output tests. Rejected for opting the test suites out.
- **Making the slot nil-by-default and opt-in.** The freeze happened with the
  defaults; the task asks for default 1.
