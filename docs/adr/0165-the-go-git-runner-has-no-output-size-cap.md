# 0165. The Go git runner captures output without the TypeScript's 32 MiB cap

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** trivial

## Context
`gitRaw` in `src/git/git.ts` runs `execFileSync` with
`maxBuffer: 32 * 1024 * 1024`. Node kills git and throws `ENOBUFS` when
stdout or stderr exceeds it, and the error then becomes a `GitError` built
from whatever stderr was read. The cap is an implementation limit of
`execFileSync`, not a documented behaviour; no test or caller relies on it,
and the exact message Node produces cannot be reproduced byte for byte.

## Decision
The private runner in `internal/git` captures stdout and stderr into memory
buffers with no size limit. A git command whose output exceeds 32 MiB
succeeds in Go where it failed in TypeScript. Everything else in the
runner follows `git.ts`: stdin empty, `Dir` set to cwd, UTF-8 decoding as
Node's `encoding: 'utf8'` decodes, one U+FFFD per maximal invalid subpart
(`jsstr.DecodeUTF8`, ADR 0286; adjacent invalid bytes such as Latin-1 `e9 e9`
give one U+FFFD each), and failures as
`git <args> failed: <trimmed stderr>`, with Go's error text when git could
not start.

## Consequences
- A huge `git diff HEAD` reaches `PendingDiff`, which truncates it to
  `maxChars` anyway, instead of failing the call.
- Memory use is bounded only by git's output.

## Alternatives considered
- **Port the cap and fail past 32 MiB.** Rejected: it would add a failure
  path whose message cannot match Node's, to preserve a limit nothing
  depends on.
