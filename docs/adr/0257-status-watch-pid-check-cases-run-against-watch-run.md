# 0257. The two `status --watch` cases of status-liveness run against `watchRun`

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

Supersedes [0254](./0254-status-watch-cases-are-ported-against-showstatus-until-watch-lands.md).

## Context
ADR 0254 ported the two cases of `describe('status --watch uses the injected
pid check')` against `showStatus`, because `watchRun` was not ported yet. It
asked the task that ports `--watch` to replace them. T6 ports `watchRun`.

## Decision
`TestStatusWatchUsesTheInjectedPidCheck` in `internal/cli/status_test.go`
calls `watchRun` with the fixture state, a no-op or counting `Sleep`, and
the injected `IsAlive`. It asserts what the TypeScript asserts:
- exit `died`, the pid check asked about exactly `[45632]`, and the resume
  command in the output;
- exactly two ticks before the run finishes, then exit `needsYou`.

The quoted-assertion comment is gone. The status subtest that expected
`--watch` to say "not ported" now asserts the watch's nothing-to-watch line
on stdout, and `status --watch` is removed from `TestNotPortedCommands`.

## Consequences
These tests now check the watcher's loop and its exit codes, not just the
liveness decision it shares with `status`.

## Alternatives considered
- Keeping the showStatus versions next to new watchRun ones: they would
  duplicate `TestStatusLiveness` without guarding anything new.
