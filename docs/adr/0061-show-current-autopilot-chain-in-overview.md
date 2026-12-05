# 0061. Show the displayed run's autopilot chain in the overview

- **Status:** accepted
- **Task:** A4
- **Reversal cost:** moderate

## Context

A4 calls for the latest chain through the read API and for the Run view to
show the chain containing the displayed run. They can differ. The run-scoped
journal stream from ADR 0045 can also miss chain events written under another
round's run ID. A link to a report needs the panel's token header.

## Decision

Return the newest readable checkpoint by the engine's start-time ordering
from `GET /api/auto`. Return null when there is no chain, or the ADR 0030
problem object when checkpoints are unreadable and none is usable. Extend
`GET /api/overview` with `autopilot` for the chain containing the current run,
following ADR 0059's zero-based round. Include the latest journal entry for
that chain by append order and indicate whether its confined report exists.
Keep the journal stream scoped to the displayed run.

The report route requires a readable checkpoint with the same chain ID and
serves only its exact `REPORT.md` path. It uses the document text envelope
and size limit from ADR 0030. The Run view links to
`#/documents/auto/<chainId>`, where Documents reads the report with the token
header and renders it using the existing Markdown viewer.

## Consequences

The Run view can show an older chain and can show an event from another round.
Updates to the chain line follow the overview poll. Each overview poll for a
chain run reads the journal, so its work grows with the journal's size.
Consumers of the latest-chain route see the persisted checkpoint shape.

## Alternatives considered

Driving the Run line from the latest-chain route would hide membership in an
older chain. Widening the feed stream would violate its run scope. Linking
directly to the API would omit the token header. Putting that token in the URL
would expose it and break the non-stream route's admission contract.
