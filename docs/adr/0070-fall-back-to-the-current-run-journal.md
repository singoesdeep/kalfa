# 0070. Fall back to the current-run journal when the named run is unavailable

- **Status:** accepted
- **Task:** P1.6
- **Reversal cost:** trivial

## Context
ADR 0045 scoped the live journal to the displayed run. The overview reads current state independently of the run directory, while ADR 0042 requires a directory for both named journal routes. A stale overview can therefore point at a run whose journal is still present but inaccessible by name.

## Decision
This supersedes ADR 0045 and carries forward its confirmed catch-up cursor, sequence ordering and run switch rules. After a named journal GET returns 404, use the default journal GET and accept the response only when it names the displayed run. Use the unscoped stream in this mode and require its events to name the displayed run. Polls retry the named GET while using the fallback and return to the scoped stream when it succeeds. Polls also reopen a permanently closed stream. ADR 0042 still governs the server routes.

## Consequences
The live feed can follow a current run without a directory. Fallback polls add a request while the directory is absent, and the fallback stream sends events for other runs over the wire before the browser discards them.

## Alternatives considered
Allowing the current run on the named routes would reverse ADR 0042 and change the server API. Polling only the default GET would delay otherwise live events until the next poll.
