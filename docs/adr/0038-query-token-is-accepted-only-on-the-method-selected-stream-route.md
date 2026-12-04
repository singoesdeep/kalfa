# 0038. Accept `?token=` only when the route the request's method selects is a stream

- **Status:** accepted
- **Task:** F1.3
- **Reversal cost:** trivial

## Context
ADR 0025 says the panel accepts `?token=` "only when a route matching the path has
`stream: true`". `server.ts` implemented that literally: it checked whether *any* route on the
path was a stream before choosing the route for the request's method. Review finding
20261204-171053:P1:2 showed the consequence: when a GET stream and a POST handler share a path, a
POST carrying the token in its query string (where it ends up in logs, history and referrers) is
authorised for the POST handler. 0025's clause is ambiguous on exactly this case, and the narrow
reading is the one the exception was meant for: `EventSource` cannot send headers; nothing else
needs the query token.

## Decision
This amends the query-token clause of ADR 0025; the rest of 0025 still governs. In
`createPanelServer`, the route is selected by path and method first; `?token=` is accepted only
when that selected route has `stream: true`. Every other `/api` request needs the
`x-kalfa-token` header. The order of answers is unchanged: a request that is not authorised gets
401 before 404 or 405, so a token-less request to a stream's path with the wrong method is 401,
not 405.

## Consequences
A non-stream route can never be reached with a query token, whatever other routes share its path.
A request with only a query token and the wrong method on a stream path now gets 401 instead of
405, which keeps the route table unprobeable without the token. Route modules still declare
`stream: true` per route and need nothing else.

## Alternatives considered
Forbidding stream and non-stream routes from sharing a path: moves a security rule into the route
table's shape. No shipped stream route shares its path today (`/api/jobs/:id/stream` and
`/api/journal/stream` stand alone; `/api/jobs` pairs a GET and a POST, neither a stream), so this
fix closes the hole for future routes rather than a reachable one in the shipped table. Keeping the path-level check and
documenting it: leaves the token leak the finding describes.
