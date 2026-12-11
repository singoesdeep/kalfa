# 0263. `kalfa auto --jsonl` prints chain events from the line the journal wrote, through an additive `OnChainLine` seam

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** moderate

## Context
In `src/cli/auto.ts`, `--jsonl` writes `JSON.stringify(event)` for each chain
event. `event` is `JSON.parse(line)` of the redacted journal line, so its keys
come out in the order the line was written, nested objects included.

In Go, `journal.Journal` gives its `onEvent` callback only a
`map[string]any`, which `auto.Options.OnChainEvent` passes on. A Go map has no
key order. If the CLI re-encoded the map, it would print sorted keys, at the
top level and in nested values such as `settings`. That breaks byte identity
with the TypeScript. Reading the journal file's last line back is not safe
either, because the runner's own journal appends to the same file.

## Decision
- `journal.Journal` gains an optional line callback, set with
  `(*Journal).SetOnLine(func(line string))`. `Event` passes it the redacted
  line it appended, without the newline, before `onEvent`. Like `onEvent`, it
  is called only when the line parses as JSON. The `journal.New` signature is
  unchanged.
- `auto.Options` gains `OnChainLine func(line string)`. `RunAutopilot` calls
  `SetOnLine(opts.OnChainLine)` on each of the three journals it builds with
  `opts.OnChainEvent`: the chain, end and round journals.
- Under `--jsonl`, `kalfa auto` sets `OnChainLine` and prints
  `jsstr.Stringify(line)` (`JSON.stringify(JSON.parse(line))`) to stdout. It
  still uses `OnChainEvent` for the `describe` line of `auto_end`.
- Under `--queue`, the CLI's `RunChain` wrapper chains the chain's own
  `OnChainLine` and `OnChainEvent`, if set, before its own handlers.

## Consequences
- The `--jsonl` chain events match the TypeScript byte for byte.
- For a single event, the stdout JSON line is now produced before the queue's
  internal `OnChainEvent` bookkeeping runs. The TypeScript runs that
  bookkeeping first. It writes nothing, so the output is the same.
- Every other caller of `journal.New` and `RunAutopilot` is unaffected: a nil
  line callback does nothing.
- Two packages outside `internal/cli` changed. Later work on the journal must
  keep calling the line callback with exactly the line it appended.

## Alternatives considered
- **Re-encode the decoded map.** Keys come out in the wrong order, so this is
  not byte-identical.
- **Change `onEvent` to receive a `*jsstr.Object`.** This preserves order, but
  it changes the signature of `journal.New`, `OnChainEvent` and every
  consumer, including the queue engine and its tests.
- **Re-read the last line of `journal.jsonl`.** This races with the other
  journals that append to the same file.
