# 0313. Gate slots and the CPU share ship as lane-ready parts, inert until the lane host is ported and hands every lane `r.gateSlots`

- **Status:** accepted; amended 2026-12-13 by L2: the lane host has landed
- **Task:** T2
- **Reversal cost:** trivial

## Context
HANDOFF H3c asks that lanes of a run with `parallel > 1` share gate slots and
get a CPU share. The Go runner has no lanes: `Runner.Run` returns
`errParallel` ("parallel lanes are not ported to Go yet") for any effective
`parallel > 1`, and the lane host is marked `G3:lanes` throughout
`internal/runner`. There is nothing yet that runs two lanes for the slots to
coordinate.

## Decision
Do not port the lane host in this task. Build what it will plug into, and
make all of it do nothing at parallel 1:

- `gates.Slots`, `gates.Lane`, `gates.RunGateIn` and `gates.RunGatesIn`;
- `process.LaneEnv`;
- `Env` on `agents.RunOptions` and `agents.InvokeOptions`;
- `Runner.gateSlots`, built in `New` from `policy.gate_slots`, and
  `Runner.parallel`, set in `Run` from `effectiveParallel`;
- `Runner.gateLane`, used by the attempt's gates, and the `laneEnvInvoker`
  wrapper in `providerInvoker`.

`errParallel` stays. The lane host, when it is ported, must:

- give every lane the run's one `r.gateSlots`;
- run each lane's gates through `RunGatesIn` with `r.gateLane(...)`,
  including the landing re-run of required gates;
- let `r.parallel` carry the effective lane count.

How the slots and the share behave is ADR 0312.

## Consequences
- A run today behaves exactly as before. The new behaviour is covered by
  tests that drive two lanes as goroutines over real stub gates, not by an
  end-to-end parallel run.
- H3c is not closed in production until the lane host lands. Anyone reading
  the config reference could believe `gate_slots` already protects a
  machine. It does not yet, because `parallel > 1` does not run at all.
- The lane host has a contract to honour. Building a pool per lane, or
  calling `RunGates` instead of `RunGatesIn`, would silently bring back the
  original overload.

## Alternatives considered
- **Port the lane host now.** It is the G3 work of docs/GOPORT.md: lanes,
  landing, renumbering, recovery. That is far beyond H3c and would be a
  large out-of-scope diff. Rejected.
- **Only the config keys and docs, with no runtime parts.** That would leave
  nothing tested and push the whole design onto the lane-host task.
  Rejected.

## Amendment (L2, 2026-12-13)
The lane host is ported (`internal/runner/lanerun.go`, ADR 0326) and
`errParallel` is gone. The contract above holds: every lane shares the run's
one `r.gateSlots` and `r.admission`; attempt gates and the landing re-run of
required gates go through `gates.RunGatesIn` with `r.gateLane(...)`; and
`r.parallel` is the effective lane count (1 when the run has no lanes). Gate
slots and the CPU share are no longer inert at `parallel > 1`.
