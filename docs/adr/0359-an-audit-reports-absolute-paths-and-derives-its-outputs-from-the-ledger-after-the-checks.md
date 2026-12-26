# 0359. An audit reports absolute paths, and derives its outputs from the ledger as it is after the checks

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** moderate

## Context
`audit.Run` joins the parts of the audit. The task leaves open the form of the
paths in `Result`, which ledger the report's finding ids come from when it
changed during the checks, what happens when two audits get the same id (it has
a resolution of one second), and what stays behind after a cancellation or a
failed write.

## Decision
- `Dir`, `Written` and the paths in `Notes` are absolute, like
  `CheckResult.LogPaths`.
- The ledger is read before the checks, only to refuse a malformed one, and
  once more after them. The findings, their ids and all outputs come from the
  second read, and `kalfa.findings.json` is the first file written to the
  repository. If it cannot be read by then, the outputs use the first read,
  the file is left alone and a Note says so.
- `NewFindings` counts what the ledger did not have, also without `Write`.
- `.kalfa/audit/<id>` is created exclusively. A taken id is an `*Error`.
- Every error but ctx's is an `*Error`, a failed write included. The `Result`
  returned with an error holds what was known by then, so a Note about a
  worktree that could not be removed is not lost.
- A cancelled audit leaves its logs in `.kalfa/audit/<id>`, without outputs.
  A cancellation after the checks have ended and writing has begun is ignored.
- An invalid config is a Note, and `redact_patterns` are then the defaults.

## Consequences
- The printed paths work from any subdirectory. JSON output differs between
  machines, so a test has to compare it relative to the repository.
- The ids in the report, the config and the ledger always agree.
- An entry added in the milliseconds between the second read and the write is
  still lost: the ledger has no lock.
- After a failed write some outputs may already be in the repository.
  `Written` lists them, and the full set is usually in `Dir`.
- With an invalid config, a secret that only a `redact_patterns` entry matches
  is not masked in the outputs.

## Alternatives considered
- **Paths relative to the repository.** Misleading when the command is run in a
  subdirectory.
- **Merging twice, for the copies and for the repository.** The copies could
  then name ids the repository's ledger does not have.
- **A suffix for a taken id.** Two audits at once measure each other's load;
  refusing the second is simpler and says so.
- **Refusing an invalid config.** The audit is how a user gets a valid one.
