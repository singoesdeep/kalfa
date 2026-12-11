# 0189. Port `landedOverReview`'s key stripping as written, as a known TypeScript bug

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
`src/state/schema.ts` says "Passthrough everywhere, deliberately", because
stripping "would silently delete fields a newer patch release added, on the
first write after the read". Every object in `RunRecordSchema` is
`.passthrough()` except `TaskRecordSchema.landedOverReview`, which is a plain
`z.object` and so strips unknown keys. A field a newer Kalfa adds to that
object is deleted by an older reader's first write, which is the failure the
comment exists to prevent. docs/GOPORT.md says to port TypeScript bugs as
they are, with a `// TODO(port):` comment and an ADR, unless a test already
pins a fix. No test pins this either way.

This record was first written in parked stash `f53694a7` as 0161, a number
since taken by another record; it lands here unchanged in substance.

## Decision
`LandedOverReview` has no `Extra` field, and the Go parser drops its unknown
keys, as zod does. `landedOverReview` in `internal/state/schema.go` carries a
`TODO(port)` naming this record.

## Consequences
The Go and TypeScript readers agree on what survives a round trip. The bug
remains in both: a future field on `landedOverReview` needs either a schema
version bump or a fix made in both implementations at once (adding
`.passthrough()` in TypeScript and an `Extra` field in Go).

## Alternatives considered
- **Keep unknown keys in Go only:** fixes the bug on one side. A file read by
  Go and then by TypeScript would still lose the keys, and the two readers
  would disagree about the same file, which the port must not introduce.
