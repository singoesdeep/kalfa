# 0060. Exclude autopilot from the panel until A4

- **Status:** superseded by 0062
- **Task:** A3
- **Reversal cost:** trivial

## Context
A3 adds the autopilot CLI command. The panel catalog requires every CLI command to have an entry or an explicit exclusion. A4 specifies confirmation and detached execution for panel-launched autopilot, and the current job manager detaches only ordinary runs.

## Decision
Add a whole-command exclusion for `auto` to the panel catalog in A3. Keep the catalog coverage check and declare the exclusion in its exact-list test and the README. A4 can replace the exclusion when it adds the panel command with the required job behavior.

## Consequences
Operators launch autopilot from the terminal. The panel rejects requests to start it, and catalog coverage continues to catch unaccounted CLI commands and options. A4 will need to update the exclusion list and its documentation when the panel gains autopilot support.

## Alternatives considered
Adding a catalog entry now would expose autopilot with the wrong job lifecycle unless A3 also implemented A4's execution behavior. Filtering the command from the coverage check would leave the panel's intentional behavior undocumented in the catalog.
