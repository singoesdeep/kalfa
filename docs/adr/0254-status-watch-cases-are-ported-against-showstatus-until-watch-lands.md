# 0254. The two `status --watch` cases of status-liveness are ported against `showStatus` until `watchRun` is ported

- **Status:** superseded by 0257
- **Task:** T5
- **Reversal cost:** trivial

## Context
T5 ports `kalfa status` without `--watch` and requires a passing Go subtest
for every `it(...)` of `tests/status-liveness.test.ts`. Two of its fifteen
cases, in `describe('status --watch uses the injected pid check')`, call
`watchRun` and assert its exit codes (`WATCH_EXIT.died`, `WATCH_EXIT.needsYou`).
`watchRun` has no Go port yet, and the task says another task will port it.
Skipping the subtests would not count as passing them. Porting `watchRun` here
would be out of scope.

## Decision
`internal/cli/status_test.go` has `TestStatusWatchUsesTheInjectedPidCheck`
with both subtests, named after the originals. They assert what `showStatus`
decides from the same fixture state and the same injected pid check:
- the check is asked about exactly `[45632]`;
- the output names `kalfa run --run-id 20261201-152808`;
- with the pid alive the run is `in progress`, and once `finishedAt` is
  written it is `finished`, with two tasks interrupted and a resume offered.

The `watchRun` exit-code assertions are quoted in a comment on the test.

The renderStatus assertions of `tests/provider-unavailable.test.ts` live in
`internal/cli` (`TestProviderUnavailableStatus`) for a related reason.
`internal/cli` imports `internal/runner`, so the runner test cannot call
`renderStatus`. The test builds the record that run leaves (`provider-test`,
finished, `stoppedEarly`, no tasks started) through `StateStore`.
`internal/runner/provider_test.go` now points to it.

## Consequences
The watch subtests guard the liveness decision that `watchRun` shares with
`status`, but they do not guard the watcher's loop or its exit codes. The
task that ports `--watch` must replace these two subtests with real
`watchRun` ports under the same names, and drop the comment.

The provider status assertion checks `renderStatus` on a hand-built record,
not on the record a real provider-unavailable run writes. If the runner
changed what it records, this test would not notice.

## Alternatives considered
- `t.Skip` the two watch subtests: rejected, because skipping is not passing.
- Port `watchRun` now: out of scope for T5, which leaves `--watch` stubbed.
- Expose an exported `cli.RenderStatus` and call it from an external
  `runner_test` package through a hook: rejected, because it adds public API
  and test plumbing only to reuse the runner harness.
