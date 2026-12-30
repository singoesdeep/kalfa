# 0352. The panel's page is tested by node, started from a Go test

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context

The page's tests ran under vitest and went away with the TypeScript (ADR 0307).
ADR 0329 notes that UI behaviour has been untestable since. What was left only
checks that the UI files are served. This task needs its view covered by a test,
without a browser or a new dependency.

## Decision

`TestPageScripts` in `internal/panelui` copies the embedded `js/` and
`testdata/*.mjs` to a temp directory with a `package.json` of type `module`, and
runs each `*.test.mjs` with `node`. The tests use `node:test` and
`testdata/dom.mjs`, a small stand-in for the DOM taken from the removed vitest
suite, and render the real view modules against a scripted API. A missing `node`
fails the test, as it does in `internal/e2e`.

## Consequences

- UI behaviour can be tested again, and `go test ./...` runs it.
- `internal/panelui` now needs Node.js 20 or later to be tested. CI has it, and
  Kalfa itself still does not need it.
- The stand-in has no layout, CSS or policy enforcement. That a browser accepts
  the blob images under the panel's policy is not covered by a test.

## Alternatives considered

- **Go tests that search the scripts for strings**: they pass with broken code.
- **A JavaScript engine in Go**: a module dependency.
- **Skipping without node**: the coverage could vanish unnoticed.
