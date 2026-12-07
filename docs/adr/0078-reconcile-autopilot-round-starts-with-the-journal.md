# 0078. Reconcile autopilot round starts with the journal

- **Status:** accepted
- **Task:** E1.2
- **Reversal cost:** trivial

## Context

Moving a round from pending to running writes both chain state and the journal. A process can exit after the state write, leaving a running checkpoint without the corresponding event.

## Decision

Save the running checkpoint before appending `auto_round`. When advancing the active round under the chain lock, check for an `auto_round` with its chain and run IDs and append it if absent. Use the existing event payload and the same journal reconciliation approach as `auto_followup`.

## Consequences

A resume repairs a missing start event and repeated resumes reuse the existing event. This adds a journal read when entering a round. A recovered event records when the repair was appended.

## Alternatives considered

Appending first leaves the opposite crash window, with a round event for a pending checkpoint. Storing a separate event flag would add another state write and leave a crash window between the append and the flag.
