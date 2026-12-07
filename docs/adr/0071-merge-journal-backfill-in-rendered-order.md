# 0071. Merge journal backfill in rendered sequence order

- **Status:** accepted
- **Task:** P1.7
- **Reversal cost:** trivial

## Context
ADR 0045 requires late journal events to appear in sequence order while
preserving the existing feed. Its sequence-to-node map allowed the view to
find insertion points by scanning every previously rendered row for each new
event. Finding 20261205-001619:F1.7:4 identified the resulting quadratic work
on the uncapped initial catch-up.

## Decision
Refine the feed implementation in ADR 0045. The store supplies unique events
in ascending sequence order. The Run view keeps a set of rendered sequences
and tracks its last rendered sequence. A batch that starts beyond that
sequence appends directly. For backfill, the view advances one cursor through
existing DOM siblings while inserting new rows in sequence order. The
run-scoped stream and confirmed catch-up cursor from ADR 0045 still apply.

## Consequences
Rendering the initial batch takes one pass. Backfill visits each existing row
at most once and preserves its node. The view still filters the full store
snapshot on each update and retains one set entry per rendered event. A
backfill near the tail can walk earlier rows before reaching its first gap.
This implementation relies on the store maintaining sorted, unique sequences.

## Alternatives considered
An indexed array with binary search could find insertion points efficiently,
but inserting into the array would shift entries and duplicate the order
already held by the DOM. Rebuilding the feed would also give linear ordering
work, but would discard existing rows and disrupt scroll behavior.
