# 0295. The Go panel joins repeated Origin headers and hands `OPTIONS *` to its own handler, as Node does

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
Two review findings from 20261209-233834 T12 concern requests that reach the Go panel
differently from the TypeScript one:
- **Repeated Origin.** `admit` read only the first `Origin` value. Node joins
  repeated `Origin` headers with `", "`; `origin` is not one of the headers Node
  de-duplicates. As a result, a request carrying the panel's own origin followed
  by `https://evil.example` was admitted by Go but refused with 403
  `forbidden_origin` by the TypeScript.
- **`OPTIONS *`.** net/http answered `OPTIONS *` itself (200, empty body) before
  `ServeHTTP` ran, with no security headers, no `no-store`, and no Host or Origin
  check. ADR 0269 lists three requests net/http answers for the panel. This was a
  fourth, unrecorded one. Unlike those three, net/http has a switch for it.

Running the built TypeScript panel (`dist/panel/server.js`) confirmed both answers:
- `OPTIONS *` with a good Host gets 405 `method_not_allowed`, with
  `Allow: GET, HEAD`, the security headers and `Cache-Control: no-store`.
- Repeated Origin headers get 403 `forbidden_origin`.

## Decision
- `admit` reads the Origin as `strings.Join(r.Header["Origin"], ", ")` when the
  header is present, and as nil when it is absent (ADR 0267). This is how the
  token header was already read.
- The panel's `http.Server` sets `DisableGeneralOptionsHandler: true`. `OPTIONS *`
  then reaches `ServeHTTP`, passes through `admit`, and falls to the static branch,
  which answers 405 exactly as the TypeScript does.
- `TestPanelSecurityServer` covers:
  - repeated Origin headers in both orders, and the own origin twice;
  - `OPTIONS *` with good headers;
  - `OPTIONS *` with a forged Host or a foreign Origin.

ADR 0269's three net/http answers are unchanged.

## Consequences
- Every request the panel's handler can receive now goes through the same
  admission checks in both ports.
- A client that sends the panel's own origin twice is refused, as in Node. No
  browser sends two Origin headers.
- Other headers still follow net/http's parsing. The token header is joined;
  `Content-Type` uses the first value, as Node keeps the first. A future handler
  that reads a new header must check how Node combines duplicates of it.

## Alternatives considered
- **Leave both as recorded gaps in ADR 0269.** Rejected: both gaps cost one line
  each to close, and neither is a limitation of net/http.
