# 0172. `internal/agents` imports `time/tzdata` so reset hints resolve IANA zones on every platform

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
Claude prints reset hints like `resets 8:04am (America/Los_Angeles)`. In
Node, `Intl.DateTimeFormat` resolves the zone from ICU's built-in data on
every platform. Go's `time.LoadLocation` reads the system zoneinfo, which
Windows does not have. On Windows it would fail unless `ZONEINFO` or a Go
installation's `lib/time/zoneinfo.zip` happened to be present. The hint
would then be dropped and the runner would fall back to its backoff.

## Decision
`internal/agents/reset.go` has a blank import of `time/tzdata`. The
embedded database (about 450 KB) is linked into every binary that imports
`internal/agents`. `time.LoadLocation` still prefers the system database
when there is one, and uses the embedded copy only otherwise.

## Consequences
- Reset hints resolve the same way on Windows, Linux and macOS, with no
  setup, and so do tests that load `America/Los_Angeles`.
- The binary grows by about 450 KB.
- Where the system database exists, it wins. A zone that changed after Go
  was released then follows the system data, as Node follows its ICU
  version. The two runtimes can disagree for zones that changed recently.

## Alternatives considered
- Building with `-tags timetzdata`. It has the same effect, but every build
  and `go test` invocation would have to remember the tag.
- Shipping a zoneinfo file and setting `ZONEINFO`. It adds an install step
  for a single-binary product.
- Importing it in `cmd/kalfa`. That would not cover this package's tests,
  and no command exists yet.
