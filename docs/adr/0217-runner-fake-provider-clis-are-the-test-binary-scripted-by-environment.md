# 0217. The runner's fake provider CLIs are the test binary on PATH, scripted by environment variables

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** trivial

## Context
`tests/provider-unavailable.test.ts` puts a fake `claude` or `codex` first on
PATH (`fakeProvider`). Each fake is a Node script with its own JavaScript
body. The Go port cannot write Go code at test time. The task asked for a
re-exec `TestMain` in `internal/runner`, modelled on
`internal/agents/helper_test.go`, with the test binary copied or linked in as
`claude`/`codex` (`.exe` on Windows). `internal/agents` uses `.cmd`/`#!/bin/sh`
shims and named modes, and its helpers cannot be imported. Two things were
left open: how a test tells the fake what to print, and how the binary gets
onto PATH.

## Decision
- `internal/runner/fakecli_test.go` holds the package's `TestMain`. When
  `KALFA_RUNNER_FAKE_CLI` is set, the binary acts as the fake and never
  reaches `m.Run`. The fake reads stdin to EOF, as the TypeScript fake waits
  for `end`. It writes `KALFA_RUNNER_FAKE_STDOUT` to stdout and
  `KALFA_RUNNER_FAKE_STDERR` to stderr, both verbatim, and exits with
  `KALFA_RUNNER_FAKE_EXIT` (0 when that is unset or not a number).
- `fakeProvider(t, provider, stdout, stderr, code)` places the test binary at
  `<t.TempDir()>/<provider>[.exe]`, prepends that directory to PATH, and sets
  all four variables with `t.Setenv`. It hard-links the binary when the volume
  allows and copies it otherwise. A TypeScript `console.log(x)` becomes `x+"\n"`
  in the stdout argument.
- The test file has no named modes. Each case passes the exact bytes the
  TypeScript fake prints.

## Consequences
- The lanes tests (G3b) and the CLI tests (G5) can script any provider output
  without adding Go code to the helper.
- Every fake in one test behaves the same, because the script lives in the
  process environment. A case that needs `claude` and `codex` to behave
  differently, or the output to change between two calls in one run, needs a
  new variable such as a per-provider prefix or a call counter file.
- `t.Setenv` rules out `t.Parallel` in these tests. The `TestMain` check runs
  only at process start, so the variables have no effect on the test process
  itself.
- Copying the binary costs a few megabytes per test where hard links fail.
  That happens only when the temp dir is on another volume.

## Alternatives considered
- **`.cmd`/`sh` shims as in `internal/agents`.** They work, but the task asked
  for the binary itself. A `.exe` also skips `cmd.exe`'s handling of a second
  batch layer.
- **Named modes (`claude-oauth`, `codex-failure`, …).** Each new TypeScript
  case would need a Go code change, and the codex cases vary their stdout and
  stderr per case anyway.
- **Importing the agents helpers.** They are not importable, and moving them
  into a shared non-test package would put test scaffolding in the build.
