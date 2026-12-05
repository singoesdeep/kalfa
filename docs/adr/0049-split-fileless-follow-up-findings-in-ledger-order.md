# 0049. Split fileless follow-up findings in ledger order

- **Status:** accepted
- **Task:** A1
- **Reversal cost:** trivial

## Context

A1 packs files in path order and allows one oversized task when a single file
exceeds the limit. ADR 0009 places findings without a file in a final area of
their own. A1 leaves open how to cap that area and how to treat paths cited in
a finding's text when deciding which findings must stay together.

## Decision

For source areas, keep findings with the same primary file together. Paths
extracted from messages and suggestions still contribute to task file lists
and dependency edges as in ADR 0009. Treat each fileless finding as an
independently packable item and chunk the fileless area in ledger order. Its
parts follow the source areas and precede the Challenges task from ADR 0013.

## Consequences

An influx of fileless findings produces bounded tasks. Ledger order keeps their
assignment stable for identical inputs, though fileless findings on related
topics may land in different tasks. Parts can still share an incidental file
reference, which serializes their work through the existing dependency chain.

## Alternatives considered

Keep all fileless findings together. This preserves a single task for that
area but lets it grow without a file-based reason. Group by paths cited in
prose. A finding can cite several files and join unrelated findings into one
oversized task.
