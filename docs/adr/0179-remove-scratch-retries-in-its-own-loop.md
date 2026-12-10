# 0179. `RemoveScratch` retries in its own loop: one attempt plus five retries 200ms apart

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
`removeScratch` in `src/agents/provider.ts` calls
`rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })`
once and swallows what it throws; the retries happen inside Node.
`tests/provider-scratch.test.ts` injects a failing `rm` and asserts it was
called exactly once. Go's `os.RemoveAll` has no retry option, so the Go
`RemoveScratch(dir, remove func(string) error)` has to retry itself, and the
injected function then sees every attempt.

## Decision
`RemoveScratch` calls `remove(dir)`; on an error it sleeps 200ms and tries
again, at most 5 more times (6 calls in all), then returns. Every error is
swallowed. Production passes `os.RemoveAll`. The ported test asserts
`calls == 1 + scratchRetries` (6) and says why it is not 1.

## Consequences
- The retry policy is the TypeScript's, and the test still pins it exactly.
- Node retries only on EBUSY, EMFILE, ENFILE, ENOTEMPTY and EPERM; this
  retries on any error. A removal that fails for another reason costs up to
  one extra second before it is left behind, which is harmless for a temp
  directory.
- The failing-removal test takes one second.

## Alternatives considered
- Pass a function that does the retrying, so the test counts one call: the
  injected seam would no longer be the thing that fails, and the retry
  loop would go untested.
- Retry only on the error codes Node retries: needs per-platform errno
  matching for no observable gain.
