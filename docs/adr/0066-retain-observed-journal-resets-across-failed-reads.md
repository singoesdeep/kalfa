# 0066. Retain observed journal resets across failed reads

- **Status:** accepted
- **Task:** P1.4
- **Reversal cost:** trivial

## Context

ADR 0042 requires the journal stream to restart numbering when the tail detects a shrink. Finding `20261205-001619:F1.5:2` showed that a failure between stat and open could clear the tail cursor before the stream received the reset. The earlier decision did not specify how to carry a detected shrink through an I/O failure.

## Decision

Keep a pending reset on each `JournalTail` once a stat observes a size below its committed offset. Read from byte zero with an empty partial line while the reset is pending. Commit the new offset and partial line and clear the pending flag when returning the reset result. A successfully observed empty replacement can return the reset immediately.

## Consequences

The next successful poll renumbers from the start even if the journal grows past the old offset during recovery. The tail carries one extra flag and may reread the entire replacement on a later poll. A shrink and regrowth that both happen between observations can still go undetected, as described in ADR 0042.

## Alternatives considered

Preserve the old offset on failure and rely on the next stat to detect the shrink again. This would recover when the file stays small, but a replacement that grows past the old offset before the retry would lose the observed reset.
