# 0367. The page check asks for HTML and keeps cookies, as a browser does

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
Before a screenshot, `browser.Shoot` sends a GET and fails on a status of 400 or
above. Go's client sends no `Accept` header and keeps no cookies. Dev servers
with a history fallback, such as webpack-dev-server, serve a single-page app's
routes only to requests that accept HTML and answer 404 to others, and some
pages set a cookie and redirect to themselves. A page that the browser would
show would then fail the check.

## Decision
The request carries a browser's `Accept` header, starting with `text/html`, and
a cookie jar that lives for that one request and its redirects. Nothing else is
imitated: the `User-Agent` stays Go's, and certificates are verified.

## Consequences
- The check agrees with the browser on the usual dev servers.
- The page is requested twice for every shot, and the browser does not get the
  check's cookies. A page whose GET has a side effect has it twice.
- A server that turns away Go's `User-Agent`, or has a self-signed certificate,
  fails the check. The browser would show its warning page for the latter.

## Alternatives considered
- **A plain GET:** fails for working single-page app routes, with a 404 that
  nobody can reproduce in a browser.
- **Asking the browser itself, over its debugging protocol:** exact, but it needs
  a websocket client, and the task allows no new dependency.
