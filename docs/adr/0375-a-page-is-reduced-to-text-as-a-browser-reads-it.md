# 0375. Where the task is silent, a page is reduced to text the way a browser reads it

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** moderate

## Context

Quotations are compared with the text of the snapshot, so text that is lost or
glued together makes a true quotation fail. The task lists the elements to drop
and those that break the line, but malformed and unusual pages are left open:
`</head>` may be omitted in valid HTML, templates and svgs nest, and charsets are
often labelled wrongly.

## Decision

- The head ends at `</head>`, or at the first tag that cannot be in a head, such
  as `<body>` or `<p>`. Other text directly in the head is dropped.
- `script`, `style`, `noscript`, `iframe` and `title` end at the first end tag of
  their own name. `template` and `svg` end at the one that matches, counting
  those nested inside. `<x/>` closes itself only in XHTML and inside `svg`.
- A tag that the page ends in is dropped. `</` before no letter, `<!` and `<?`
  are skipped to the next `>`. Any other `<` that starts no tag is text.
- White space is Unicode white space, no-break spaces included. `<br><br>` leaves
  one blank line and so do more. Everything inside `pre` is kept, blank lines too.
- US-ASCII is read as windows-1252, as ISO-8859-1 is. The five bytes without a
  meaning in it are invalid and become U+FFFD. A UTF-8 byte order mark outweighs
  the charset of the header and is removed.
- A Content-Type without a `/` counts as missing.

## Consequences

- The snapshot has the text a reader sees in most pages, without a parser that
  builds a tree. Work is linear and nothing recurses.
- Only the elements that the task lists break the line. Neighbours of others,
  such as two `option`s or `address`es, are joined without a space.
- Text hidden by CSS or an attribute is in the snapshot, and text that a script
  would add is not.
- In XHTML, CDATA sections are skipped as they are in HTML.

## Alternatives considered

- **Dropping everything up to `</head>`**: loses the whole text of a valid page
  that omits it.
- **Ending `template` and `svg` at the first end tag**: shows the rest of a
  nested one as text.
- **Replacing the undefined bytes by control characters, as browsers do**: the
  task asks for U+FFFD for invalid bytes.
