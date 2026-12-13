# 0312. Heavy gates take a slot from one in-process pool per run, per gate, and gates and agents get a CPU share in their environment

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
HANDOFF H3c: with `parallel: 3` every lane ran its full gates whenever it was
ready, and every test runner sized itself to the whole machine; the machine
crashed. The task asks for `policy.gate_slots` (default 1), a per-gate
`heavy` (default true), a slot wait that is journalled, shown in
`kalfa status` and not counted against the gate's timeout, and a CPU share
(`KALFA_LANES`, `GOMAXPROCS`, `GOFLAGS=-p`, `VITEST_MAX_WORKERS`) for gates
and agents.

Several things were left open:

- The Go runner has no lane host yet. `Runner.Run` returns `errParallel` for
  any effective `parallel > 1` (`internal/runner/runner.go`, the `G3:lanes`
  markers), so no production path runs two lanes today.
- "Repository-wide" could mean a pool inside one process or a lock on disk
  shared by processes.
- Whether a lane holds its slot across all its heavy gates or takes it per
  gate.
- How the new keys parse without changing what an old config parses to: the
  parity goldens under `testdata/parity/config` serialise the parsed config.
- Where the wait shows in `kalfa status`, which renders from the run record,
  not from the journal.

## Decision
**Scope.** The lane host is not ported here (ADR 0313). `gates.Slots` is a
counting semaphore (a buffered channel) of `policy.gate_slots` slots.
`gates.Lane{Parallel, Slots, OnSlotWait, OnSlotAcquired}` is what a gate run
knows about its lane. `RunGateIn`/`RunGatesIn` take a `Lane`, and
`RunGate`/`RunGates` are those functions with the zero `Lane`, which is
today's behaviour exactly. The `Runner` builds one pool in `New`, and every
lane must be given that pool.

**One pool in the process.** README says one run at a time per repository,
enforced by `.kalfa/run.lock`. All lanes of that run live in one process, so
an in-process pool is the repository-wide pool. There is no lock file for
slots.

**Per gate.** A heavy gate (`gate.IsHeavy()`: `heavy` unset or true) takes a
slot right before it starts and releases it when it returns, on every path.
A lane gives the slot back between its gates. A gate with `heavy: false`, a
lane with parallel ≤ 1, or a nil pool takes nothing.

**The wait comes before the gate.** `RunGateIn` acquires the slot first.
Only then does it start the duration clock, call `Sinks` and `OnStart`, and
create the timeout timer inside `runShell`. The wait is therefore in neither
`timeout_ms` nor `durationMs`, and the journal's `command_started` is when
the command really started. A free slot is taken with a non-blocking try and
reports nothing. Only a real wait calls `OnSlotWait`, then `OnSlotAcquired`
with how long it took. If ctx ends while the gate waits, the gate returns
`ok: false`, `exitCode: -1` and "was aborted while it waited for a gate
slot", without starting and without any observer callback.

**Journal and status.** The runner journals and emits `gate_slot_wait`
`{taskId, attempt, phase: "gate", name, inUse, slots}` and
`gate_slot_acquired` `{taskId, attempt, phase, name, waitedMs, acquired}`.
`journal.Describe` prints both, so `kalfa status --watch` shows them. Plain
`kalfa status`, when the run is live, reads the journal with
`journal.SlotWaits` and lists the waits that have no `gate_slot_acquired`
yet under "waiting for a gate slot (policy.gate_slots):". A `run_start` or
`run_end` of the run clears the open waits.

**CPU share.** `process.LaneEnv(parallel)` returns nothing for parallel ≤ 1.
Otherwise it returns `KALFA_LANES=<parallel>` and, only for names
`os.LookupEnv` does not find (case-insensitive on Windows),
`GOMAXPROCS=<n>` and `VITEST_MAX_WORKERS=<n>`, with
n = max(1, `runtime.NumCPU()` / parallel). An unset or blank `GOFLAGS`
becomes `-p=<n>`. A `GOFLAGS` with no `-p`/`--p` field gets ` -p=<n>`
appended, and one that has such a field is left alone. Gates append these
after their `CI`/`NO_COLOR` entries. Agents get them through new `Env`
fields on `agents.RunOptions` and `agents.InvokeOptions`. `cmd.Env` is set
only when `Env` is non-empty. `Runner.providerInvoker` wraps every builder,
reviewer and planner invoker in `laneEnvInvoker` when `r.parallel > 1`.

**Config.** `policy.gate_slots` is `*int` (an integer ≥ 1, read through
`Policy.Slots()`, default 1). `gates[].heavy` is `*bool` (read through
`Gate.IsHeavy()`, default true). Both use `omitempty`, so a config without
the keys parses to the same struct and serialises byte for byte as before;
no config golden changed. A gate built in code (the isolation setup
commands) has `Heavy` nil, which counts as heavy, but it runs through
`RunGate` with no lane and takes no slot.

**Docs and goldens.** `kalfa validate` prints the slots and the share only
when `parallel > 1`, so the `parallel-full` validate golden and the matching
unit case gained three lines. The `kalfa init` template gained comments, so
`testdata/parity/init/config-*.yaml` and the init-validate e2e golden were
updated to the new text. Those goldens came from the TypeScript, which no
longer exists; the Go template is now the reference.

## Consequences
- Nothing changes for any run today; see ADR 0313 for what the lane host
  must do to reach this.
- Per-gate slots let two lanes interleave: lane A's `typecheck`, then lane
  B's `test`, then lane A's `test`. Each gate's run is bounded; a lane's
  sequence of gates is not. Holding a slot across a lane's gates would give
  each lane a cleaner run, but a light gate between two heavy ones would then
  hold a slot.
- The pool does not coordinate separate processes. A second Kalfa process on
  the same repository (a different checkout, or the run lock bypassed) has
  its own slots. If that happens, the slots need a lock file under
  `.kalfa/`.
- A gate's environment can now differ by lane count. A suite that reads
  `GOMAXPROCS` to size itself, or a flaky test that is load-sensitive,
  behaves differently under `parallel > 1` than when run by hand.
- `kalfa status` reads the whole journal when the run is live. The journal
  is append-only across runs, so this grows with history. It is linear and
  only done for a live run.

## Alternatives considered
- **A lock file per slot under `.kalfa/`.** It would coordinate across
  processes, but the run lock already rules out a second run, and it would
  bring stale-lock recovery, pid checks and Windows file-locking problems for
  nothing. Rejected.
- **Holding the slot for all of a lane's gates.** Simpler to reason about one
  lane's history, but it forces a choice about light gates that fall between
  heavy ones, and it keeps a slot through work that does not need one.
  Rejected in favour of per gate.
- **Plain `int`/`bool` fields with defaults filled in by the parser.** This
  follows the `parallel` precedent, but every parity config golden would
  gain `gate_slots` and `heavy`, and gates built in code would default to
  light (Go's zero `false`). Rejected for pointers with accessor methods.
- **Showing the wait through the `phase` event's detail.** The phase is not
  persisted in the run record either, so plain `kalfa status` still could
  not see it, and a dedicated pair of events carries `waitedMs`. Rejected.
