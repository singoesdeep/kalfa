# 0324. `internal/e2e` declares the kalfa binary's sources to the go test cache by reading them in TestMain

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** trivial

## Context
`internal/e2e` builds `cmd/kalfa` with `go build` at run time and drives the
binary through the parity scenarios. `go test` keys a cached result on the
test binary's own build inputs plus the files and environment variables the
test touched while it ran. The kalfa binary's sources are not imports of the
e2e package and were never opened by the test, so an edit to them (the
cutover run's T4 changed the skill text `kalfa init` writes) replayed a
cached pass and a go-test gate passed on stale results (docs/HANDOFF.md
H3b). The handoff offered two fixes: declare the inputs, or run the package
with `-count=1` in the gate.

## Decision
`internal/e2e/inputs_test.go` adds a `TestMain` that, before any test runs,
opens and reads to the end:

- `go.mod` and `go.sum`;
- every regular file under `cmd/` and `internal/` that is not a `_test.go`
  file and not inside a `testdata` directory, which covers the non-test Go
  sources and the `go:embed` assets (`internal/panelui/ui/...`);
- every file under `testdata/parity/e2e`, the scenarios and the fake
  provider the shims run with node (the test never opens the latter itself).

go test logs each file a test opens inside the module (through
`internal/testlog`) and folds that file's stat information (size and
modification time, not its contents) into the cache key, so changing or
even touching any of them makes the next `go test ./internal/e2e/` run
again instead of printing `(cached)`. If any file cannot be read, TestMain
fails the package rather than run with its inputs undeclared.
`TestBuildInputsCoverTheBinarysSources` checks that the list holds
representative entries (`cmd/kalfa/main.go`, an embedded UI file, the fake
provider) and no test files.

Checked by hand: `go test ./internal/e2e/` passed, then printed `(cached)`;
after appending a comment to `internal/cli/auto.go` it ran again (9.3s);
after reverting the comment (same contents, new modification time) it ran
again and then printed `(cached)`, which shows the key is stat-based.

## Consequences
- The suite gate can keep running plain `go test -p 4 ./...`; the e2e
  package reruns exactly when something it depends on changed, and stays
  cached otherwise.
- The input list is a directory convention, not the package graph: a new
  top-level source directory outside `cmd/` and `internal/`, or a scenario
  input outside `testdata/parity/e2e`, has to be added to `buildInputs` or
  the old staleness comes back for it.
- It over-approximates: a change to any non-test file under `internal/`,
  including tools such as `internal/tools/gofmtcheck` that are not in the
  binary, reruns the e2e package (about 10s).
- The key is stat-based, so a checkout or touch that leaves contents equal
  still reruns the package; that is the safe direction. go test also does
  not cache a run that opened a file modified within the last couple of
  seconds.

## Alternatives considered
- **`-count=1` in the gate:** always correct, but makes every gate pay the
  full e2e run even when nothing changed and leaves developers' own
  `go test` runs stale. Rejected.
- **Computing the binary's real file set with `go list -deps`:** exact, but
  spawns the go tool at TestMain and still has to add embed patterns and
  testdata by hand; the directory walk is simpler and errs toward rerunning.
- **Reading only the `.go` files the task named:** would miss the
  `go:embed` panel UI assets, which change the binary too.
