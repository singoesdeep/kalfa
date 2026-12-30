# 0373. The citation check reports each mistake once, at its cause

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** trivial

## Context

The problems go to the researcher word for word. One mistake can break several
rules: a malformed source line also leaves its citations without a source, and
a failed fetch leaves its quotations unfound. The task says that a quotation
from a source that could not be fetched is not reported again, and that one
citing only binary files has a message of its own. It leaves the mixed cases
open.

## Decision

- A quotation passes as soon as one fetched text it cites has it. Failing that,
  if any source it cites has no entry, no snapshot or a failed one, nothing is
  said about the quotation: that source is reported itself. Otherwise, if all
  are binary, it cannot be checked; if some are text, it is not found in those.
- A citation whose source line is there but malformed is not reported as
  lacking a source.
- Of two sources with one number the second is reported and left out of
  `Document.Sources`, so numbers in it are unique.
- A citation without a source is reported once per number and block.
- Snapshots belong to sources by number. Their URL is not compared, since a
  redirect may change it.

## Consequences

- The list is short and each entry is something to change.
- A wrong quotation can stay unmentioned until the source beside it is fixed, and
  then costs another round. The document never passes meanwhile, because the
  cause is reported.
- Whoever fetches the sources must number the snapshots as the sources are and
  must not hand over snapshots of an earlier version of the document.

## Alternatives considered

- **Reporting every broken rule**: complete, but it asks for corrections to text
  that is right.
- **Reporting an unfound quotation although one of its sources failed**: the
  quotation may well be in the failed one.
