# 0067. Match attempt setup log paths to the lane writer

- **Status:** accepted
- **Task:** P1.5
- **Reversal cost:** trivial

## Context
ADR 0040 requires the panel to serve writer-named artifacts. It grouped attempt setup logs with gate logs, which allows nested paths and arbitrary basenames. The lane setup writer in `src/runner/runner.ts` builds each name from the one-based command index and writes directly into the attempt's `setup` directory.

## Decision
Replace the attempt setup path rule in ADR 0040 with `setup/setup-<index>.{stdout,stderr}.log`, where the index uses decimal digits, starts at one, and has no leading zero. Use the same rule for run detail and direct downloads, including the resolved download path.

## Consequences
Run detail and downloads accept the same lane setup files. If the lane writer changes its path format, the panel allow-list must change with it. A stray file with a valid writer name can still pass the name check.

## Alternatives considered
The shared gate rule supports configured names and nesting, which the lane setup writer does not use. A provenance manifest would require writer changes and a way to handle existing runs.
