# 0039. Missing-Host and unsupported-Expect requests go through the panel's own checks, Host and Origin first

- **Status:** accepted
- **Task:** F1.3
- **Reversal cost:** trivial

## Context
Review finding 20261204-171053:P1:3: Node's HTTP server answers two kinds of request before the
panel's handler runs. An HTTP/1.1 request without `Host` gets Node's bare 400 (the panel requires
403), and an `Expect` header other than `100-continue` gets Node's bare 417, without the security
headers docs/PANEL.md requires on every response or the API's JSON error envelope. Fixing it means
choosing what the panel answers to an unsupported expectation, and where that answer sits among
the Host, Origin and token checks of ADR 0025.

## Decision
- `createServer` is called with `requireHostHeader: false`, so a request with no `Host` reaches
  the handler and is refused by `hostAllowed` with 403 `forbidden_host`, like any other bad Host.
- The cross-cutting first steps of the handler — security headers and `Cache-Control: no-store`,
  then the Host check (403), then the Origin check (403) — are one function, `admit`, used both by
  the request handler and by a `checkExpectation` listener.
- An unsupported `Expect` passes `admit` and is then answered `417` with
  `{ "error": { "code": "expectation_failed", "message": ... } }`, for static and API paths alike.
  The token is not checked first: a 417 reveals nothing about the route table and runs no handler.
- `Expect: 100-continue` keeps Node's default: Node sends `100 Continue` and calls the handler,
  which applies every rule as usual.

## Consequences
Every response the panel's handler could have produced now carries the panel's headers.
Node still answers on its own for malformed requests it cannot parse (400), oversized headers
(431) and request timeouts (408); those are out of this decision. A future cross-cutting check
that must run before any answer has to go into `admit`, not into the handler body, or the 417 path
will skip it.

## Alternatives considered
Checking the token before answering 417 on `/api`: consistent with "401 before 404", but adds an
ordering rule for a response that discloses nothing. Accepting every expectation and calling the
handler would leave clients without a clear indication that the expectation was unsupported.
[RFC 9110 §10.1.1](https://www.rfc-editor.org/rfc/rfc9110.html#section-10.1.1) permits a `417` response
for an expectation other than `100-continue`. The panel returns `417` to tell clients that their
expectation could not be met.
