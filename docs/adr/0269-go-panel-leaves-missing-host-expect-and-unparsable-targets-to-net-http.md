# 0269. The Go panel leaves a missing Host, an unsupported Expect and an unparsable target to net/http's own answers

- **Status:** accepted
- **Task:** T12
- **Reversal cost:** expensive

## Context
ADR 0039 makes the TypeScript server route two requests Node would answer itself through the
panel's admission checks: an HTTP/1.1 request without `Host` gets the panel's JSON 403
`forbidden_host`, and an `Expect` other than `100-continue` gets the panel's JSON 417
`expectation_failed`, after the Host and Origin checks, with the security headers. Go's
`net/http` server answers these before any handler runs, and has no option to hand them over:
- an HTTP/1.1 request without `Host`: `400 Bad Request: missing required Host header`, plain text;
- any `Expect` other than `100-continue`: a bare `417 Expectation Failed` with an empty body,
  whatever the Host or Origin;
- a request target `url.ParseRequestURI` rejects, such as `/%`: `400 Bad Request`, plain text.
None carries the panel's security headers, `Cache-Control: no-store` or JSON error envelope. The
task fixes the server as a plain `http.Handler` on `net/http`.

## Decision
The Go port accepts net/http's answers to these three requests instead of matching ADR 0039. It
does not write its own HTTP/1.1 parser or wrap connections to intercept them. ADR 0039 stays the
decision for the TypeScript server; this record is where the Go port departs from it. The ported
tests assert Go's behaviour and cite this record: net/http's 400 for the two missing-Host rows of
"answers %s with the panel's own status, headers and JSON error" and for the `/%` traversal row,
and net/http's 417 for the Expect row, for "documents the panel 417 ...", and for both requests in
"applies the Host and Origin checks before answering an unsupported Expect header". Each of those
assertions also checks that the panel's headers and JSON are absent, so the test fails if the
behaviour changes. `Expect: 100-continue` still works: net/http sends `100 Continue` when the
handler reads the body.

## Consequences
None of these responses reaches a handler or reveals anything, so the security properties hold:
a missing or forged Host never gets a 2xx, and no traversal target is served. What is lost is
uniformity. These responses carry no CSP, `nosniff`, `no-referrer` or `no-store`, and a client
gets plain text instead of `{ "error": ... }`. With a forged Host plus an unsupported Expect, the
client sees 417 where the TypeScript gives 403. A client written against the TypeScript server's
JSON errors must handle a non-JSON 400 or 417. Malformed requests that Node also answers itself
(oversized headers, bad syntax) were already outside ADR 0039. Closing this gap later means
replacing or fronting `net/http`'s connection handling.

## Alternatives considered
Wrapping each accepted `net.Conn` to rewrite the request line or headers before net/http parses
them: fragile, and wrong for pipelined requests. A hand-written HTTP/1.1 server: far beyond this
task and a large security surface. Putting a reverse proxy in front: still net/http underneath.
