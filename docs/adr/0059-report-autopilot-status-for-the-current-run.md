# 0059. Report autopilot status for the current run

- **Status:** accepted
- **Task:** A3
- **Reversal cost:** trivial

## Context
A3 calls for a single autopilot line in status and an object in JSON but leaves the object fields unspecified. A2 also describes autopilot events in status and watch.

## Decision
Use the current run ID to look up chain membership. Use the zero-based round and follow-up cap used by the engine and report. Expose `chainId`, `round`, `maxRounds`, `phase` and, when present, `lastStop` or `endReason` under `autopilot`. Print the A3 summary line in one-shot status and describe the individual journal events in watch.

## Consequences
Scripts get a compact view and can distinguish an interrupted invocation from an ended chain. The initial run displays as round zero. The terminal reason is available in JSON, watch and the report.

## Alternatives considered
Exposing the full chain checkpoint would couple status consumers to the persistence format. Replaying all autopilot events in one-shot status would exceed the single-line display in A3.
