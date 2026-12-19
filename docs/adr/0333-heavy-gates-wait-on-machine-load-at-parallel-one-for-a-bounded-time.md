# 0333. A heavy gate with no lane running waits on the machine's load for at most `policy.gate_load_wait_max_ms`, then starts under load

- **Status:** accepted
- **Task:** M2
- **Reversal cost:** moderate

## Context
On 2026-12-14 the machine froze while two Kalfa processes each ran a full
`go test` gate; one of them ran at `parallel: 1`. ADR 0314's admission only
held gates in a run with lanes: `process.Admission.Gate` admitted at once
with no lane registered, and `gates.Lane.acquire` asked `Admit` only at
`Parallel > 1`. M1 (ADR 0331) added a machine-wide slot; this task adds a
load wait at parallel 1, bounded because a single run cannot free memory
other programs hold.

The task fixed the thresholds (the existing `min_free_memory_mb` and
`max_cpu_busy`), the new setting's name and default (5 minutes), and that a
gate starts after the bound with the journal and its artifacts saying so.
Left open:

- whether the bound also applies to gate waits in a run with lanes;
- what `gate_load_wait_max_ms: 0` means;
- how "started under load" is carried and where it is written;
- what keeps the test suites, which run Kalfa with the real
  `process.SystemProbe` under a saturated `go test -p 4`, from waiting 30
  minutes per heavy gate;
- the order against the run's slot and the machine slot.

## Decision
**Admission.** `process.Admission` gains `SetSoloGateWait(d)` (zero by
default, so a bare `NewAdmission` behaves as before). `Gate(ctx, Waiter)`
now returns `(ok bool, underLoad string)`. With `lanes == 0` and a positive
solo wait it reads the probe and, while the reading is over a limit, waits,
re-reading every `recheck` (default 5 s), with each pause shortened to the
time left. When the time runs out it admits the gate and returns the
reading's reason as `underLoad`; the `Waiter.OnDone` reading then has the
new `Check.UnderLoad` set. A ctx that ends first admits nothing, as before.
With lanes the rule of ADR 0314 is unchanged and unbounded: the lane counts
as idle and a gate goes when every running lane is idle.

**Gates.** `gates.Lane.Admit` is now `func(ctx, gate) (ok bool, underLoad
string)` and is asked for every heavy gate at any `Parallel`, still before
the run's slot (parallel > 1 only) and the machine-wide slot, so a gate held
on load holds no slot. A light gate asks nothing. A gate admitted under load
gets `types.GateResult.StartedUnderLoad` (`startedUnderLoad`, `omitempty`,
the reason), which the state parser types like the other passed-through gate
keys, so it is kept in the attempt's gate record in `state.json`.

**Config.** `policy.gate_load_wait_max_ms` is an `*int` ≥ 0, `omitempty`,
read through `Policy.GateLoadWaitMax()` (default 1 800 000 ms). `0` turns the
parallel-1 wait off: the gate is admitted at once without reading the
machine, exactly the behaviour before this record. The `kalfa init`
template is not changed, so the parity goldens stay as they are; the setting
is documented in the README and GUIDE.

**Runner.** `New` calls `SetSoloGateWait(policy.GateLoadWaitMax())` on the
run's admission unless `Options.InsideGate` is set. The journal reuses
ADR 0314's `load_wait` / `load_admitted` with `kind: "gate"`, so `kalfa
status` lists the wait under "waiting for the machine" with no new reader;
`load_admitted` gains `underLoad: true` after a bounded wait ran out, and
`journal.Describe` words it "gate <name> started under load after waiting
<n>s (policy.gate_load_wait_max_ms): <reason>". The gate's
`command_finished` event carries `startedUnderLoad`, and the runner writes
`gates/<name>.load.txt` into the attempt's artifacts beside the gate's
streams. The gate's stdout/stderr logs are not touched: they stay the
command's own output.

**Nesting.** `process.InsideGate()` is whether `KALFA_IN_GATE_SLOT` is set
(ADR 0331). `kalfa run` and the autopilot pass it as
`runner.Options.InsideGate`; a Kalfa run started inside another run's heavy
gate is part of that gate's load and must not wait on it. The environment is
read only in the CLI wiring, never in `process.Admission`, `gates` or
`runner`, so tests of the feature itself are not switched off when the
outer acceptance gate sets the variable. The TestMains of `cli`, `auto`,
`queue` and `panel`, and the e2e environment, already set it, so their
runs never wait on the real probe.

## Consequences
- At parallel 1 a heavy gate on a loaded machine now costs up to 5 minutes
  of waiting before it runs (amended: the first draft said 30, and waited
  the full bound before every gate). A machine that sits above the limit
  all the time, as a desktop with a browser, a game launcher and chat apps
  can, would otherwise pay the bound on every gate of every attempt. So once
  a wait runs out the run treats the load as the machine's baseline: later
  heavy gates start under load at once, until a reading under every limit
  ends that and the wait applies again. The machine-wide slot (ADR 0331),
  not this wait, is what keeps two Kalfa runs' heavy gates apart.
- The gate's own load is not in the reading (it has not started), but a
  previous gate of the same attempt that just ended may still be releasing
  memory; the 5 s recheck absorbs that.
- Like ADR 0314, the reading comes before the machine slot; after a long
  slot wait the load may have changed. The slot is not re-checked.
- The 25% default floor is resolved from the probe's total each reading.
- "Started under load" is a record, not a retry policy: the attempt still
  counts, and the retry prompt's CPU note of ADR 0314 is unchanged.
- The nesting opt-out depends on `KALFA_IN_GATE_SLOT`, which is only set by
  a gate holding a machine slot. With `machine_gate_slots: 0` the outer gate
  sets nothing, so a Kalfa run inside it does wait on the load (bounded).
- In a run with lanes a gate can still wait without bound while another
  lane keeps working; ADR 0314's escape, not this bound, ends that wait.

## Alternatives considered
- **Apply the bound to lane gate waits too.** It would change ADR 0314's
  rule, which the task asked to keep, and the all-idle escape already rules
  out a deadlock there. Rejected.
- **`0` meaning "wait without bound".** An unbounded wait at parallel 1 can
  hold a run forever on a machine another program keeps loaded, which is
  what the bound exists to avoid; "0 = off" matches `machine_gate_slots: 0`.
  Rejected.
- **Changing `Waiter.OnDone`'s signature for the under-load flag.** It
  would touch every waiter for one case. Rejected for a field on `Check`.
- **Writing the under-load line into the gate's stdout log.** The log is the
  command's verbatim stream, which the operator reruns and compares.
  Rejected for a separate `.load.txt` artifact.
- **Reading `KALFA_IN_GATE_SLOT` inside the admission or runner.** The outer
  acceptance gate sets it for the whole suite, which would switch off the
  feature's own tests. Rejected for a CLI-resolved option.
