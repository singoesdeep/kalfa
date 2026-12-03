# 0001. Record the ADR renumber map as file-name pairs, under the event `adrs_renumbered`

- **Status:** accepted
- **Task:** K2
- **Reversal cost:** moderate

## Context
SPEC W3 asks for the renumber mapping to be recorded in a journal event
(`adrs_renumbered`, "with task id and `{from, to}` pairs") and in the attempt's
`decision.json`, and for an exported helper that applies "such a mapping" to text,
so that W4 can rewrite ADR numbers in stored findings. It does not say what a
`from`/`to` value is: a bare number (`0007`) or the record's file name
(`0007-cache.md`). `renumberAdrs` already returned file-name pairs, and those already
rode on the `adr_renumbered` event and on `task_landed`. The spec's event name
(`adrs_renumbered`) differs from the existing one (`adr_renumbered`).

## Decision
- One shape everywhere: `AdrRenumbering = { from: '0007-slug.md', to: '0009-slug.md' }`
  (exported from `src/adr/adr.ts`). `renumberAdrs` returns it. The journal event,
  `decision.json` (`adrsRenumbered`, present only when something was renumbered) and
  `applyAdrRenumbering(text, mapping)` all take exactly that array. W4 can pass what it
  reads from the journal straight to the helper.
- `applyAdrRenumbering` also accepts bare-number pairs (`{from: '0007', to: '0009'}`).
  When a reference carries a slug (`adr/0007-x`, a link to `0007-x.md`) and the map
  knows slugs for that number, the slug must match. A path to a different record that
  happens to share the number is left alone. `ADR 0007` has no slug, so the number
  alone decides.
- The event is renamed from `adr_renumbered` to `adrs_renumbered`, as the spec names
  it. It now carries `{taskId, attempt, renumbered, rewritten}`, where `rewritten`
  lists the lane files whose references changed. `task_landed` keeps its `renumbered`
  field in the same shape.

## Consequences
- The slug survives in the record, so a reader can tell which record moved, not just
  which number did, and slug-aware matching is possible.
- Consumers must parse the leading four digits themselves when they want only numbers.
  The helper does this.
- Anything that read journals for `adr_renumbered` now has to look for
  `adrs_renumbered`. Older journals contain only the old name. Nothing in Kalfa read
  that event. One test expectation was updated to the new name.

## Alternatives considered
- **Bare-number pairs.** These are simpler for W4, but they drop the slug. With a
  lane that wrote two records with one number, they cannot be told apart, and a link
  to another record with the same number would be rewritten wrongly.
- **Emitting both event names.** This duplicates every renumbering in the journal for
  no consumer. Rejected.
