# 0036. Rendered markdown links leave the panel only for http(s); relative links resolve to panel routes or render as text

- **Status:** accepted
- **Task:** P5
- **Reversal cost:** trivial

## Context
docs/PANEL.md P5 says the markdown renderer turns `http:`, `https:` and relative links
into links and renders anything else as plain text. A relative link in an operator
document (`../SPEC.md`, `0007-x.md`, `#section`) cannot work as an `href` in the panel:
the server serves no repository files (404), and a `#fragment` would be read by the
hash router as a view name and silently send the operator to the Run view. The
document did not say what a relative link should do.

## Decision
- The parser (`js/lib/markdown.js`) is policy-free about destinations it allows: it
  emits a `link` node with `kind: 'external'` for http/https and `kind: 'relative'`
  for a relative path, after removing whitespace and control characters as a browser
  would. Every other scheme, a protocol-relative `//host`, and a backslash-led target
  become a `text` node holding the link's original source, e.g.
  `[label](javascript:alert(1))`. Raw HTML is never parsed; it stays text.
- The DOM builder (`js/viewers.js` `markdownNodes`) renders external links with
  `target="_blank"` and `rel="noopener noreferrer"`, and asks an optional
  `resolve(href)` callback for relative ones. The Documents view resolves a relative
  path against the current document's directory and, when it names another listed
  document in the same root, links to its `#/documents/<root>/<path>` route. Anything
  unresolved (fragments, files the panel does not list) is rendered as the link's text
  with a dotted underline and the target in its `title`, not as a link.

## Consequences
Links between ADRs, SPEC and review documents work inside the panel, and no link can
navigate the page somewhere unintended. In-page fragment links do nothing — the
headings have no ids — which is a small loss on long documents. Markdown in History
(reports, plan revisions) has no resolver, so its relative links are all text.

## Alternatives considered
- Keeping relative `href`s as written: every one would 404 or hijack the router.
- Dropping relative links to text in the parser: loses ADR-to-ADR navigation, which
  is the most common link in these documents.
