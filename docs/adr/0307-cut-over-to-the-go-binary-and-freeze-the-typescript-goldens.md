# 0307. Cut over to the Go binary: remove the TypeScript and npm package, freeze the parity goldens, superseding the generator part of ADR 0283

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** expensive

## Context
The Go port (docs/GOPORT.md) is complete, so the TypeScript implementation in
`src/`, its vitest suite in `tests/`, and the npm package files
(`package.json`, `package-lock.json`, `tsconfig.json`, `vitest.config.ts`)
are removed. Several things still leaned on them:

- The parity goldens under `testdata/parity` were regenerated from the
  TypeScript by `scripts/parity.mjs` and `scripts/e2e-parity.mjs` (ADR 0283
  chose the tsx-driven end-to-end generator).
- Two Go tests read TypeScript source at run time:
  `internal/cli` `TestVersionMatchesTypeScript` read `src/version.ts`, and
  `internal/journal` `TestDescribeHandlesEveryTypeScriptEventType` read the
  case labels of `describe()` in `src/cli/watch.ts`.
- Eight Go test sites read `tests/fixtures/state/` (`interrupted-run.state.json`,
  `stale.run.lock`).
- The gofmt gate was a Node script, `scripts/gofmt-check.mjs`.
- `bench/run.mjs` ran `dist/cli/main.js` with node.
- `go.mod` had an `ignore` block for `./dist` and `./node_modules`.

## Decision
- Delete `src/`, `tests/`, the npm/TypeScript config files and the scripts
  that only served the TypeScript (`copy-panel-assets.mjs`, `parity.mjs`,
  `e2e-parity.mjs`, `ts-test-gate.mjs`, `smoke.mjs`, `gofmt-check.mjs`).
  `dist/` is not tracked at that commit, so there is nothing to delete.
- The parity goldens are frozen as generated from commit
  `6a692f3da48769f0f4f1bedf0990f88a0258bfef` and are maintained by hand with
  the Go behaviour from now on; `testdata/parity/README.md` says so. This
  supersedes the part of ADR 0283 that regenerates the end-to-end goldens
  through tsx; its scenario format, environment and normalisation still hold.
  A golden changes only with an intended Go behaviour change, and an ADR says
  why.
- `tests/fixtures/state/` moves, unchanged, to `testdata/fixtures/state/`,
  and every Go test reads it there. `tests/fixtures/panel/` had no Go reader
  and is deleted.
- The two TypeScript cross-checks become frozen checks:
  `TestVersion` pins `Version` to `"0.1.0"`, the value `src/version.ts` held,
  and still checks `kalfa --version`. In `internal/journal`, `describedTypes`
  (which equalled `describe()`'s case labels at the commit above; the test
  passed there) is now the frozen list. The test keeps asserting that
  `Describe` answers every listed type. It now also checks that the list
  equals the set of types the TypeScript-generated journal golden
  (`testdata/parity/journal/describe.expected.json`) gives a line, that the
  list has no duplicates, and that an unknown type gets no line. The
  generator required an event for every type `describe()` handled, so that
  golden still carries the TypeScript's list.
- The gofmt check is a Go program, `go run ./internal/tools/gofmtcheck`. It
  runs `gofmt -l` (the toolchain's own gofmt from GOROOT/bin, else gofmt on
  PATH) on whichever of `cmd/` and `internal/` exist in the current directory.
  It exits 1 when gofmt lists a file or fails, and 0 otherwise.
- `bench/run.mjs` runs the binary named by `KALFA_BIN`, else `kalfa` on PATH,
  and first probes it with `--version`.
- The `ignore` block leaves `go.mod`: `dist/` no longer exists, and
  `node_modules/` holds no `.go` file (`go list ./...` lists nothing under it)
  and will not be installed once the run's `npm ci` setup goes.

## Consequences
- Nothing a user installs needs Node or npm. Node remains a test-time tool for
  the end-to-end suite's fake provider, the `node -e` gates in tests, and the
  plain-JavaScript `bench/`.
- The TypeScript can no longer arbitrate a disputed behaviour. To see what it
  did, check out the commit named above. A golden that is wrong has to be
  fixed by reasoning and an ADR, not by running a generator.
- The version is now pinned in two places (`internal/cli/version.go` and
  `TestVersion`), so a version bump edits both.
- The `kalfa.yaml` gate still runs the main checkout's
  `scripts/gofmt-check.mjs` by absolute path. A later task must point it at
  `go run ./internal/tools/gofmtcheck`, and drop `setup: ["npm ci"]`.
- A future `node_modules/` that ships `.go` files would be walked by
  `go ./...` again. That needs an npm install in the repository, which nothing
  here does any more.

## Alternatives considered
- **Keep `src/version.ts` and `src/cli/watch.ts` as test data.** That
  contradicts the goal (no file under `src/`) and would keep a frozen copy of
  code that looks live.
- **Delete the two TypeScript cross-check tests.** That would drop the checks
  on `--version` and on `Describe` covering every type, so they were
  rewritten instead.
- **Re-implement the golden generators in Go.** Generating goldens from the
  code under test makes them circular: they would agree with any bug.
- **Use `go/format` in-process instead of running gofmt.** That is close but
  not identical to what `gofmt -l` reports, and the gate is specified as
  `gofmt -l`.
- **Keep `./node_modules` in the go.mod ignore block.** It is harmless, but
  nothing is left to ignore in a fresh checkout, and the task asks for the
  block to go when that is so.
