# 0314. Lanes and heavy gates wait on machine load read through an injected probe; runs sample memory into machine.json and flag gate failures under load

- **Status:** accepted; amended 2026-12-19 by M2 (ADR 0333): a heavy gate with no lane running waits on the machine too, bounded by `policy.gate_load_wait_max_ms`
- **Task:** T3
- **Reversal cost:** moderate

## Context
HANDOFF H3c ("Lanes start without looking at the machine", "Load-sensitive
tests feed back") asks for a probe that reads free and total memory and how
busy the CPU is. It asks for `policy.min_free_memory_mb` (default 25% of RAM)
and `policy.max_cpu_busy` (default 0.9). In parallel mode a new lane, and a
heavy gate, should wait while the machine has no room; the wait should be
journalled and shown by `kalfa status`; and the first lane must never be held.
The task also asks for memory samples in `machine.json`, and for a note in
the retry prompt when a gate failed on a saturated CPU.

Several things were open:

- The Go runner still has no lane host. `Run` returns `errParallel` for
  `parallel > 1` (ADR 0313), so nothing starts a second lane today.
- "The first lane" could mean the lane with index 0 or any lane that starts
  when none is running. It was also not said what keeps heavy gates from
  deadlocking when every lane waits for one on a machine that stays loaded.
- Whether the load check comes before or after the gate slot of ADR 0312.
- Where a probe comes from in tests, where `go test -p 4` itself saturates the
  CPU, and how often "a short window" for the CPU should be.
- How the note reaches the prompt without changing the frozen prompt goldens.
- macOS has no cgo-free way to read CPU counters.

## Decision
**Probe.** `process.Probe` is `Sample(ctx) Load`. `Load` has `MemKnown`,
`TotalMB`, `FreeMB`, `CPUKnown` and `CPUBusy` (0 to 1). `process.SystemProbe`
reads memory once, then CPU counters twice, `Window` apart (default 250 ms).
On each platform it uses:

- **Windows:** `GlobalMemoryStatusEx` (`ullAvailPhys`) and `GetSystemTimes`
  (kernel time includes idle). These are hand-written procs on the existing
  `kernel32` handle, as ADR 0311 did, with no x/sys.
- **Linux:** `/proc/meminfo` (`MemAvailable`, else `MemFree + Buffers +
  Cached`) and the `cpu` line of `/proc/stat`. idle and iowait count as not
  busy.
- **macOS:** `hw.memsize` through `syscall.Sysctl`, and `vm_stat` (free +
  inactive + speculative + purgeable pages, with a 2 s timeout). The CPU is
  unknown there.
- **Elsewhere:** everything is unknown.

An unknown figure never holds anything back. The parsers live in an untagged
file, so they are tested on every OS.

**Config.** `policy.min_free_memory_mb` is an `*int` ≥ 0 that is nil when
unset. The 25% default is resolved per reading from the probe's total, so it
needs no total in the config. `policy.max_cpu_busy` is a `*float64` in
(0, 1] read through `Policy.CPUBusyLimit()`, default 0.9. Both are
`omitempty`, so old configs parse and serialise byte for byte as before, as
in ADR 0312. `numberChecks` gained an upper bound (`hasMax`) for the latter.
"Saturated" means busy is strictly greater than the limit. "Low memory" means
free is strictly below the floor.

**Admission.** `process.Admission` counts `lanes` (admitted, not yet
released) and `active` (those lanes not waiting for a gate admission).

- `Lane(ctx, Waiter)` admits at once, without reading the machine, when
  `lanes == 0`. This is "the first lane": any lane that starts with none
  running. Otherwise it reads the machine and waits while the reading is over
  a limit, re-reading every `LoadRecheckInterval` (default 5 s) and at once
  whenever `lanes` or `active` changes.
- `Gate(ctx, Waiter)` admits at once with no lane registered (no lane host).
  Otherwise the calling lane counts as idle while it waits, and the gate is
  admitted whatever the machine reads when `active == 0`. When every running
  lane is waiting on its gate, one goes. It counts as active again under the
  same lock, so only one goes.
- `Waiter.OnWait` is called once when a start is first held.
  `Waiter.OnDone` is called once when the wait ends, admitted or cancelled.
  The runner journals and emits these as `load_wait` and `load_admitted`:
  `{taskId, attempt (gates only), kind: "lane"|"gate", phase: "gate" (gates
  only), name, freeMb, totalMb, minFreeMb, cpuBusy, maxCpuBusy, reason}`,
  plus `waitedMs` and `admitted` on the second. `journal.Describe` prints
  both. `kalfa status`, for a live run, lists the open ones under "waiting for
  the machine (policy.min_free_memory_mb, policy.max_cpu_busy):" through
  `journal.LoadWaits`. That reader shares one scanner with `SlotWaits`.

**Before the slot.** `gates.Lane.Admit` is called for a heavy gate at
parallel > 1 before the slot is taken. A lane held on load therefore holds no
slot. If the order were reversed, a lane waiting for the slot would count as
active, and the gate holding the slot would wait on load forever. A refused
admission (ctx done) ends the gate as aborted, "waited for the machine's load
to drop", without starting it. Like the slot wait, the load wait is outside
the gate's timeout and duration.

**Inert until the lane host, like ADR 0313.** The Runner builds one
`r.admission` in `New` when `Options.MachineProbe` is set. `r.gateLane`
hands its `Admit` hook to every gate lane. `r.admitLane(taskID)` is what the
lane host must call before it starts a lane, releasing it when the lane ends.
Today nothing calls `admitLane`, and `gateLane`'s hook is reached only at
parallel > 1. Both are tested by driving lanes as goroutines. ADR 0313's
contract for the lane host gains this: share `r.admission`, call
`admitLane` per lane, release it when the lane ends.

**Live at parallel 1: `machine.json` and the load note.**

- `Run` starts a sampler after the `errParallel` check when there is a probe
  and an artifact store. It samples at once, then every
  `MachineSampleInterval` (default 10 s), and once more when `Run` returns.
  After every sample it rewrites `.kalfa/runs/<run-id>/artifacts/machine.json`
  (temp file, then rename):
  `{runId, intervalMs, peak: {usedMb, at} | null, samples: [{at, usedMb,
  freeMb, totalMb, cpuBusy}]}`. A figure the probe could not read is left
  out. A failed write is ignored; the file is a record of the run, not part of
  it. A resumed run (same run id) loads the file first and appends to its
  samples, keeping the old peak unless a new reading beats it.
- While each attempt gate runs (from the observer's `OnStart` to its
  `OnFinish`), the CPU is read at once and every `LoadWatchInterval` (2 s),
  and the busiest reading is kept. A blocking gate failure whose busiest
  reading was over `max_cpu_busy` gets `types.Feedback.LoadNote` (`loadNote`,
  `omitempty`). `prompts.RetryPrompt` prints it after the gate's fenced
  output, never inside `Detail`, which is quoted verbatim and feeds the
  history section. With no note the prompt is byte for byte what it was.

**Who probes.** `Options.MachineProbe` nil means no probing at all: no
admission, no `machine.json`, no note. Runner tests leave it nil, so a
loaded test machine cannot change their prompts. `kalfa run` and the
autopilot pass `process.SystemProbe{}`.

## Consequences
- Every CLI run now writes `machine.json` and reads the CPU during each gate.
  A gate shorter than the 250 ms window may get no CPU reading, and then never
  gets the note. The last sample adds up to one window to the end of a run.
- The load wait and the gate-deadlock escape let a gate start on a loaded
  machine when every lane waits. That is deliberate: a held run that makes no
  progress is worse than a slow one. A new lane, by contrast, keeps waiting
  while any lane runs.
- A new lane can still be admitted on a loaded machine when all the lanes
  that held it have finished, which is "the first lane" again.
- The load is read before the slot is taken, so it can be stale by the time a
  slot frees after a long wait.
- On macOS the CPU is never read, so lanes there wait only on memory, and no
  gate failure there is ever flagged as under load.
- H3c's admission is not live until the lane host lands. Until then only
  `machine.json` and the load note change anything.
- The note is a hint to the worker, not a retry policy: the attempt still
  counts.
- The note fires on one reading over the limit, and that reading includes the
  gate's own CPU use. A `go test ./...` gate that uses every core can
  saturate the machine by itself, even at parallel 1, so most of its
  failures will carry the note. The note says "may be", and the worker is
  told to check, not to dismiss the failure. A stricter test (several
  readings, or load from outside the gate's job) is left for when the note
  proves noisy.

## Alternatives considered
- **"First lane" as lane index 0.** A run whose first lane finished could then
  hold every later lane forever on a machine that stays loaded. Rejected for
  "no lane running".
- **Load check after the slot.** A lane holding the slot while waiting on load
  blocks every other heavy gate, and the slot waiters count as working, so
  the escape never fires. Rejected.
- **Nil probe means the system probe.** It is simpler for callers, but every
  runner test would read the real machine, and under `go test -p 4` a
  saturated CPU would add the note to retry prompts. Rejected for an explicit
  probe from the CLI.
- **Deriving "saturated during the gate" from the 10 s run samples.** Most
  gates are shorter than the interval. Rejected for a per-gate watch.
- **Appending the note to `Feedback.Detail`.** It would put Kalfa's words
  inside the verbatim, fenced gate output and into the "already tried" line.
  Rejected.
- **golang.org/x/sys or cgo for the probe.** These are a new dependency, and
  cgo is unavailable in the cross-OS vet. Rejected, as ADR 0311 rejected
  them.
