# 0075. Canonicalize repository paths in follow-up plans

- **Status:** accepted
- **Task:** E1.3
- **Reversal cost:** trivial

## Context

Finding `20261205-222731:A1:2` showed that alternate spellings of a path could split a file across tasks and bypass dependency edges. ADR 0009 defines dependencies by shared files, and ADR 0049 keeps findings for a single primary file together. Neither specifies the form used to compare paths, and existing ledger entries can contain alternate spellings.

## Decision

At plan time, apply the existing trim and slash conversion followed by Node's `path.posix.normalize`. Use that result for area grouping, primary file buckets, and task file lists, including paths extracted from finding text. Use those file lists to build dependency edges. Preserve ledger paths and reopened-finding matching as described in ADR 0008 and ADR 0013.

## Consequences

The planner uses the same path identity for new and existing entries, including when a finding names a file in prose. Lexical normalization works without a checkout of the referenced file. It cannot infer file aliases created by symlinks or case-insensitive filesystems, and a task's canonical file list may differ from the spelling quoted in its finding details.

## Alternatives considered

Normalizing on ingestion alone would leave existing ledger paths and paths cited in prose outside the fix. Resolving paths through the filesystem would make planning depend on whether the reviewed paths still exist in the current checkout.
