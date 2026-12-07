# 0064. Disable optional Git locks for Doctor's status check

- **Status:** accepted
- **Task:** P1.1
- **Reversal cost:** trivial

## Context
Opening the panel's Doctor view runs `git status` in the operator's checkout.
Git can write refreshed stat data to the index during this check. Finding
`20261205-001619:F1.1:1` suggested narrowing the README's description of
server writes, leaving open how Doctor should behave.

## Decision
Have `runDoctor` call the existing `statusEntries` parser with
`{ optionalLocks: false }`. The helper prepends Git's `--no-optional-locks`
flag for that invocation. Both the HTTP endpoint and the CLI use `runDoctor`.

## Consequences
Doctor still detects working-tree changes and leaves the index untouched by
its status check. Repeated checks may reread files whose metadata has changed
until another Git command persists the refreshed stat data. Other callers
retain Git's default behavior and can opt out of optional locks when needed.

## Alternatives considered
Changing only the README would document the side effect but leave the Doctor
request able to write to the checkout. Disabling optional locks for every
status call would also work, with a broader impact on Kalfa's Git workflows.
