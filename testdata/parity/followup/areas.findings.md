# Open review findings: run 20261201-120000

Round 1. Written by `kalfa followup` from `kalfa.findings.json`; the ledger is the record, this list is regenerated from it.

6 open finding(s): 1 blocker, 3 major, 2 minor.

## T1

- **major** `src/runner/lanes.ts:42`: Lane landing contradicts ADR 0009 (see docs/adr/0009-cache.md) (`20261201-120000:T1:1`)
  - suggestion: Follow ADR-0009
- **minor** `src\runner\runner.ts:7`: retry count is off by one (`20261201-120000:T1:2`)

## T2

- **major** `./src/cli/main.ts:300`: status reads the lock wrong; the fix belongs in src/runner/lanes.ts too (`20261201-120000:T2:1`)
- **blocker** `README.md`: a <tag> & an "quote" and café, see https://example.com/a/b.html and x:src/a.ts (`20261201-120000:T2:2`)
  - suggestion: mention src/a.b.c/ and tests/x.test.ts.

## T3

- **minor** `crates/tohum-proto/src/frame.rs:1`: frame length unchecked; compare crates/tohum-proto/src/codec.rs (`20261201-120000:T3:1`)
- **major** `src/main.ts`: entry point (`20261201-120000:T3:2`)
