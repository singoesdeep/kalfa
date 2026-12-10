# 0267. The panel security checks read an absent Origin as a nil pointer, and an absent Host or token as the empty string

- **Status:** accepted
- **Task:** T11
- **Reversal cost:** trivial

## Context
`src/panel/security.ts` takes optional inputs whose absence means something different from an empty
value: `originAllowed(origin?: string, port, host?)` allows a request with no Origin header
(`undefined`) but refuses an empty one (`''`); `host` is optional and, when given, ties the Origin
to it; `tokenMatches(expected, given?: string | null)` and `hostAllowed(host?: string, port)` refuse
both a missing and an empty value. Go has no `undefined`, so each needs a Go form. ADRs 0223 and 0237
already settle the general rule for this port: optional TypeScript values are pointers where the
zero value is meaningful, and zero values otherwise.

## Decision
Following 0223 and 0237:
- `OriginAllowed(origin *string, port int, host string) bool`: `nil` is no Origin header (allowed),
  a pointer to `""` is an empty header (refused). The server passes `nil` when
  `r.Header.Values("Origin")` is empty.
- `host == ""` in `OriginAllowed` means "not given". The server only calls it after `HostAllowed`
  passed, so a real Host is never empty there.
- `HostAllowed(host string, port int)` and `TokenMatches(expected, given string)` treat `""` as
  missing and refuse it, exactly as the TypeScript refuses both `undefined` and `''`.

## Consequences
Call sites read like the TypeScript, and only the Origin check carries a pointer. The server must
not flatten a missing Origin to a pointer to `""` (for example via `r.Header.Get`): that would
refuse every request that sends no Origin, a same-origin GET or curl. It must test for presence
first. Several Origin headers are not joined as Node joins them; the
server decides which one it passes.

## Alternatives considered
A separate `present bool` argument: one more positional argument and a convention not used
elsewhere in the port. Taking `http.Header` directly: couples a pure function to net/http and
leaves the TypeScript's signature behind.
