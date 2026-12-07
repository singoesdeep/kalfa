# 0094. Detect journal rewrites in place by re-checking the last consumed bytes, and hold an unfinished line as bytes

- **Status:** accepted
- **Task:** F1.7
- **Reversal cost:** trivial

## Context
ADR 0084 indexes the latest autopilot event per chain from a `JournalTail`
kept across overview polls, and accepted one limitation: a journal truncated
and rewritten to its old length or longer on the same inode looks like an
append, because `JournalTail` (`src/cli/watch.ts`) only reset when the
file's size dropped below its offset. Finding 20261206-001551:C2.5:1 showed
the cost: an equal-length rewrite leaves the overview serving a deleted
event indefinitely, and a longer one leaves its `seq` out of step with
`GET /api/journal`. Finding 20261206-001551:C2.5:2 showed that the tail
decoded each read separately and joined the text to the held-back line, so a
poll ending inside a multibyte UTF-8 character cached U+FFFD in place of
it. Both live in `JournalTail`, which `kalfa status --watch`, the journal
stream and the overview index share.

## Decision
This supersedes ADR 0084. Everything 0084 decided about the overview index
(where it lives, its key, `dev`/`ino` replacement, `seq` counting, serving
what is known after a failed read, describing only the returned event)
stands unchanged; what changes is how `JournalTail` notices a rewrite, and
the limitation 0084 accepted is withdrawn.

- `JournalTail` keeps a checkpoint: the last `JOURNAL_CHECKPOINT_BYTES`
  (256) bytes it consumed, ending at its offset.
- On every read where the file did not shrink and no reset is pending, it
  opens the file (a file gone between the `stat` and the `open` reads as
  nothing new, like a failed `stat`), reads the bytes at `[offset - checkpoint.length, offset)`
  and compares them with the checkpoint. A short read or any difference sets
  the pending reset, exactly as a shrink does, so ADR 0066's retention of an
  observed reset across failed reads applies to it too. This check happens
  before the "nothing new" early return, so an equal-size rewrite is seen.
- The unfinished last line is held as a `Buffer`, not a string. Each read
  appends the new bytes, cuts at the last `0x0A` byte (which never occurs
  inside a multibyte UTF-8 sequence), decodes only the complete lines, and
  keeps the remaining bytes undecoded for the next read. A reset discards
  the held bytes and the checkpoint.
- State (offset, held bytes, checkpoint, pending reset) is committed only at
  the end of a successful read, as before.

## Consequences
Every consumer of `JournalTail` gets both fixes and already handles `reset`.
A poll that finds nothing new now costs an `open` and a read of at most 256
bytes, where it used to cost only a `stat`; a poll is every few seconds, so
this is negligible. A rewrite that leaves the 256 bytes before the old
offset byte-for-byte identical is still indistinguishable from an append:
for example a same-length edit confined to earlier lines, such as changing
an older event while keeping the last one. The index then keeps serving
what it read from those earlier lines until the file shrinks or is
replaced. Rewriting the journal in place is still not something
Kalfa does; tools that edit it should still replace it through a new file.

## Alternatives considered
- **Hash everything consumed so far:** detects any rewrite, but makes each
  poll read the whole file again, which is what ADR 0084 removed.
- **Compare `mtime`:** an append changes it too, so it cannot tell an append
  from a rewrite; and its resolution is coarse on some filesystems.
- **A `StringDecoder` across reads:** fixes the split character, but the
  decoder's internal state must be reset in step with the offset and held
  line; cutting held bytes at the last newline is simpler and keeps the
  "decode complete lines only" rule obvious.
