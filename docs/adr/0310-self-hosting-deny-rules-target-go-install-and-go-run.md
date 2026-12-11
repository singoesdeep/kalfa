# 0310. Kalfa's own deny rules block `go install` of `./cmd/kalfa` and `go run ./cmd/kalfa run|stop|auto` instead of the npm and `dist/` forms

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
This repository's `kalfa.yaml` denies a self-hosted builder the commands that
would reach the runner judging it: re-pointing the global `kalfa`
(`npm link`, `npm install -g`, `npm i -g`, `npm uninstall -g`) and starting or
stopping a run (`kalfa run|stop|auto`, `node dist/cli/main.js run|stop|auto`).
After the cutover (ADR 0307) the npm and `dist/` forms guard nothing — there
is no package to link and no `dist/` — while the Go ways to do the same
thing were not denied: `go install` of this module's `cmd/kalfa` replaces
the installed runner, and `go run ./cmd/kalfa run|stop|auto` starts or stops
a run from the task's checkout. The task asked for the frozen-copy advice to
become its Go equivalent and for `kalfa.yaml` to keep every comment that still
applies, but did not say what the deny list should become.

## Decision
In `policy.deny_commands`, for both `Bash(...)` and `PowerShell(...)`:

- remove `npm link`, `npm link:*`, `npm install -g:*`, `npm i -g:*`,
  `npm uninstall -g:*` and `node dist/cli/main.js run|stop|auto:*`;
- add `go install ./cmd/kalfa`, `go install ./cmd/kalfa:*`,
  `go install github.com/singoesdeep/kalfa/cmd/kalfa:*`,
  `go run ./cmd/kalfa run:*`, `go run ./cmd/kalfa stop:*`,
  `go run ./cmd/kalfa auto` and `go run ./cmd/kalfa auto:*`;
- keep `kalfa run:*`, `kalfa stop:*`, `kalfa auto`, `kalfa auto:*`, and every
  rule that is about publishing or git (`npm publish:*` and friends stay:
  they are about what a builder may do to any project, not how Kalfa is
  installed).

README's *Developing Kalfa with Kalfa* describes exactly this list.

## Consequences
- A self-hosted builder cannot replace the installed runner with the common
  `go install` spellings or start/stop a run through `go run`.
- Deny rules are prefix matches, so other spellings still get through:
  `go install ./...` (which installs `cmd/kalfa` too), `go build -o <somewhere
  on PATH>`, `go install .\cmd\kalfa`, a `cd cmd/kalfa && go install`, or a
  built binary run by path. The rules block the obvious
  mistake, not a determined builder — as the npm rules did.
- `go build ./cmd/kalfa` and `go run ./internal/tools/gofmtcheck` stay
  allowed; the builder needs them.
- The parity fixture `testdata/parity/config/repo-full/kalfa.yaml` is a
  frozen copy and keeps the old rules; it tests config parsing, not this
  repository's policy.

## Alternatives considered
- **Deny `go install:*` outright.** Blocks installing any Go tool a task
  might legitimately need; too broad.
- **Keep the npm rules beside the Go ones.** They match nothing that can
  happen in this repository any more and would mislead a reader about how
  Kalfa is installed.
- **Change nothing.** Leaves the self-hosting protection silently gone.
