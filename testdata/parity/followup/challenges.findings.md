# Open review findings: run r-two

Round 3. Written by `kalfa followup` from `kalfa.findings.json`; the ledger is the record, this list is regenerated from it.

5 open finding(s): 1 blocker, 2 major, 2 minor.

## T1

- **major** `src/runner/lanes.ts:405`: lanes still land out of order (`r-two:T1:1`)
- **minor** `src/runner/lanes.ts:10`: an ordinary finding in the same file (`r-two:T1:2`)

## T2

- **blocker** `src/cli/main.ts:22`: reopens an entry with an empty adr (`r-two:T2:1`)
  - suggestion: see src/runner/lanes.ts
- **major**: reopens an entry the ledger no longer has (`r-two:T2:2`)

## T3

- **minor** `src/cli/main.ts`: an area task (`r-two:T3:1`)
