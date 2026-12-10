# 0275. The panel serves a chain checkpoint as written, minus its plan, after validating it through `state.ParseChainFile`

- **Status:** accepted
- **Task:** T14
- **Reversal cost:** moderate

## Context
`GET /api/auto` (src/panel/data/auto.ts) serves the newest chain checkpoint
as `JSON.parse` returned it, without its `plan` key. `readChainFile` only
checks `chainId`, `startedAt` and the runs' ids, so a checkpoint missing
other keys is served without them. The tests write checkpoints like that
and expect the body to be the file's contents. The Go reader,
`state.ReadChainFile`, returns a `state.ChainState` struct. Marshalling that
struct would add every key the file lacks (`settings`, `branchTemplate`,
`residual`, and per round `branch`, `status`, `costUsd`...) as zero values.
Reading the file twice, once to validate and once to serve, would let an
atomic rewrite fall between the two reads. The overview's per-journal event
index (ADR 0084, ADR 0094) is a module-level `Map` in TypeScript, and Go
handlers run concurrently.

## Decision
- `internal/state` gains `ParseChainFile(data, path, id)`. It holds the body
  `ReadChainFile` used to have, with the same checks and errors, and
  `ReadChainFile` now reads the file and calls it.
- `internal/panel/auto.go` reads each confined checkpoint once. It validates
  the bytes with `ParseChainFile`, which gives the struct the round lookup and
  `NewestChainFirst` sort use. It also keeps `jsstr.Parse` of the same bytes.
  `latestChain` serves that document with the `plan` key removed and the other
  keys in file order.
- The event index is a package-level map keyed by the journal's confined
  path, as in the TypeScript, and a mutex is held for each whole lookup. A
  file's identity is the `os.FileInfo` of an open handle and is compared with
  `os.SameFile`. On Windows a FileInfo from `os.Stat` would read the file id
  later, by path.

## Consequences
The served chain is byte-for-byte what the autopilot wrote, minus the
snapshot, which is what the UI and the TypeScript tests expect. A future key
the autopilot adds reaches the panel without a code change. That includes a
key the panel should not show, so new resume state must be removed here the
way `plan` is. Concurrent overview polls of the same journal take turns. A
poll is a stat plus the appended bytes, so this costs little.

## Alternatives considered
- Marshal `state.ChainState`: it adds zero-valued keys the file does not
  have, and the shape would change whenever the struct changes.
- Read the file once to validate and again to serve: there is a race between
  the reads, and it does twice the I/O.
- Duplicate `readChainFile`'s checks in the panel: the rule "port nothing
  twice" rules this out.
