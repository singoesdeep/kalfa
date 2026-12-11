# 0168. Gate results keep the TypeScript's marker-inclusive `truncated` check and report Go's start error text

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context
Two parts of `runGate` in `src/gates/gates.ts` cannot be ported both
exactly and sensibly.

- `truncated` is set when `trimmed.length < output.trim().length`, where
  `trimmed` already includes the `[... N characters trimmed ...]\n` marker.
  An output only a little longer than `max_output_chars` is trimmed, yet the
  marker makes the result longer than the original, so `truncated` stays
  unset. That is a TypeScript bug.
- The could-not-be-started message embeds `(err as Error).message`, Node's
  spawn error (`spawn /bin/sh ENOENT`, ...). Go's `exec.Cmd.Start` errors
  read differently (`chdir ...: no such file or directory`), and Node's text
  cannot be reconstructed from them.

## Decision
- `RunGate` sets `Truncated` with the same comparison, in UTF-16 units
  (`jsstr.Len`), under a `// TODO(port):` naming this record.
- The message is `Gate "<name>" could not be started: <err.Error()>`: the
  fixed prefix byte for byte, then Go's error, under a `// TODO(port):`
  naming this record, as ADR 0165 does for the git runner.

## Consequences
- The Go and TypeScript results agree on `truncated` for every output.
  Fixing the check later (compare the kept tail, or the trimmed length
  before the marker) has to change both.
- The text after the prefix of a start failure differs between the two
  implementations; nothing parses it.

## Alternatives considered
- **Fix `truncated` in Go only.** Rejected: GOPORT.md says to port bugs,
  and state files written by the two would disagree.
- **Map Go errors to Node's spawn messages.** Rejected: there is no
  reliable mapping, and it would only cover the common cases.
