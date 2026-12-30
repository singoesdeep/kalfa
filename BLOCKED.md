# Blocked

Tasks Kalfa would not finish on its own. These need you.

## T6: The runner snapshots the cited sources and runs the citations gate on every research task
- **When:** 2026-12-30T11:22:59.628Z
- **Reason:** reviewer could not run: timed out after 900000ms

```
GATES: all passed on the final attempt.

FULL EVIDENCE: .kalfa/runs/20261226-072449/artifacts/T6/1/
  (paths are under C:\Users\singo\Desktop\kalfa)
  .kalfa/runs/20261226-072449/artifacts/T6/1/builder.stdout.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/builder.stderr.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/builder.tools.jsonl
  .kalfa/runs/20261226-072449/artifacts/T6/1/builder.report.md
  .kalfa/runs/20261226-072449/artifacts/T6/1/diff.patch
  .kalfa/runs/20261226-072449/artifacts/T6/1/diff.stat.txt
  .kalfa/runs/20261226-072449/artifacts/T6/1/gates/gofmt.stdout.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/gates/gofmt.stderr.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/gates/go-vet.stdout.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/gates/go-vet.stderr.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/gates/go-test.stdout.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/gates/go-test.stderr.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/review.request.json
  .kalfa/runs/20261226-072449/artifacts/T6/1/review.raw.txt
  .kalfa/runs/20261226-072449/artifacts/T6/1/review.stdout.log
  .kalfa/runs/20261226-072449/artifacts/T6/1/review.stderr.log

WORKER'S FINAL REPORT:
# T6 report: citations gate wired into the runner

Every research attempt now has its cited sources fetched and saved as snapshots by Kalfa. The built-in `citations` gate then checks the document against those snapshots before any configured gate runs.

## Verification
- `gofmtcheck` and `go vet ./...` are clean.
- Tests pass for the four packages I changed: `internal/runner`, `internal/cli`, `internal/auto` and `internal/queue`. After some later edits to two capability tests were reverted, I re-ran only the version and capability tests in `auto` and `queue`, not those whole packages.
- I did not run `go test -p 4 ./...`, because the task says never to run the whole suite.
- No existing test and nothing under `testdata` changed, and nothing is committed.

## What changed
- **Gate and snapshots** (`internal/runner/research.go`, new): it clears the task's snapshot directory, fetches the sources, writes the snapshots and raw responses, and checks the citations. After the configured gates it also catches later changes to the document or snapshots, and snapshots that git ignores.
- **Attempt loop** (`attempt.go`, `product.go`):
  - A failed citations gate skips the configured gates and sends the full problem list to the next attempt.
  - The task's own snapshot directory no longer counts as stray.
  - Snapshots are listed among the task's products, and the reviewer gets only the `.txt` ones.
- **Version**: a new `Version` option goes from the CLI through `auto` and `queue` to the 

If the worker is right and the blocker above is wrong, the work is in the stash below and only needs committing.

DECISIONS RECORDED: 1 — the worker's own account of its choices.
  In the stash below, under docs/adr/. They are not in your tree.

ABANDONED WORK: parked in stash b83a420352d9b022e45cf75e689c8405822e1997
  git stash list          find it
  git stash apply b83a420352d9b022e45cf75e689c8405822e1997
                          bring it back into the working tree
```

## T7: A codex researcher: web search detected and turned on, and its document written by Kalfa
- **When:** 2026-12-30T11:22:59.856Z
- **Reason:** dependencies not satisfied: T6
