# 0302. Keep the suite gate at `go test -p 4 ./...` with no further test changes: after T1-T4 it runs in about 2m15s

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
T5 asks for a whole-suite measurement after T1-T4 (records 0297-0301), a
second round of speed-ups on the slowest remaining package if the suite is
still over 3 minutes, and a flakiness check of the packages T1-T4 changed.
Before T1-T4, `go test -p 4 -count=1 -json ./...` took 6-9 minutes on the
Windows development machine (internal/cli 309s, internal/queue 274s,
internal/runner 181s, internal/e2e 55s, internal/auto 54s, internal/git 50s).

The open choice was whether to keep tuning the slowest package (internal/cli)
even though the 3-minute budget is already met.

## Decision
Measured on 2026-12-11 on the same machine, from a clean tree at commit
57f7224:

`go test -p 4 -count=1 -json ./...`: **130s wall**, exit 0, no failing test.
A second run, `go test -p 4 -count=1 ./...` (the gate command's form):
**137s wall**, exit 0. Both wall times include compilation.

Per package (package elapsed in the JSON run / plain run; packages under 7s
omitted):

| Package | Before T1-T4 | After (json run) | After (plain run) |
|---|---|---|---|
| internal/cli | 309s | 86.9s | 91.1s |
| internal/queue | 274s | 54.8s | 63.4s |
| internal/runner | 181s | 51.8s | 58.5s |
| internal/gc | <40s | 38.5s | 38.1s |
| internal/auto | 54s | 36.8s | 39.4s |
| internal/e2e | 55s | 19.1s | 18.4s |
| internal/review | <40s | 17.6s | 19.8s |
| internal/gates | <40s | 17.1s | 17.5s |
| internal/doctor | <40s | 15.2s | 14.7s |
| internal/panel | <40s | 14.6s | 14.9s |
| internal/state | <40s | 13.3s | 17.4s |
| internal/agents | <40s | 12.9s | 13.8s |
| internal/followup | <40s | 9.5s | 10.5s |
| internal/process | <40s | 8.0s | — |
| internal/git | 50s | 7.0s | <10s |

Slowest single top-level tests in the JSON run: internal/queue
TestQueueReportJournalAndNotify 33.9s, internal/gc TestKalfaGc 20.3s,
internal/cli TestQueueCommand 11.4s.

Flakiness check: `go test -p 4 -count=3 ./internal/cli ./internal/queue
./internal/runner ./internal/e2e ./internal/auto ./internal/git` passed all
three iterations of every package (391s wall for the six packages together),
so no flaky test was found and no fix was needed.

Because the suite is under 3 minutes, T5 changes no test code. The gate stays
`go test -p 4 ./...`.

## Consequences
- The gate costs about 2m15s instead of 6-9 minutes. internal/cli is now the
  longest package (~90s) and sets the floor of the wall time at `-p 4`.
  internal/queue and internal/runner follow at ~55-63s.
- The margin is about 45s. A slower or busier machine, or new git-heavy tests
  in internal/cli, internal/queue or internal/gc, can push the suite back over
  3 minutes. Re-measure with the same command and per-package breakdown
  before adding more of them.
- Under `-count=3` with only the six heavy packages competing, internal/cli
  took ~130s per iteration against ~87s in the full run. Package time depends
  heavily on what else runs concurrently. That is an observation: no
  measurement here separates CPU, disk or process-spawn cost.
- One clean run of three iterations does not prove the absence of rare
  flakes. It shows that T1-T4 brought in no flake that recurs.

## Alternatives considered
- **Apply the levers again to internal/cli (its remaining sequential
  tests).** Rejected. The criterion is already met, and the task limits
  the second round to the case where the suite is over 3 minutes. More
  parallelism in internal/cli would also add risk to the tests that stay
  sequential under record 0297: the `TestRun*` tests use `t.Setenv`, and
  `TestAutoCLI`, `TestAutoSignal` and `TestQueueCommand` stay sequential
  around the shared run-invoker seam. Record 0297 already puts about 60s of
  internal/cli's time in those sequential tests.
- **Raise `-p` above 4.** Rejected. The gate command is fixed by the
  verification list, and this machine crashed under heavier parallel
  load (three parallel Kalfa lanes) on 2026-12-09.
