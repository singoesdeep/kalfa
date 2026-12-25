# 0351. The panel serves a task's recorded products from its commit, and shows images through blob URLs

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** moderate

## Context

The Run view has to show the files a non-build task made, images in place. Until
now the panel served no repository file except the listed documents, a fact ADR
0036 builds on. The files were made by a model, the checkout may have changed
since, an `img` element cannot send the token header, and ADR 0038 accepts the
token in a query only on stream routes.

## Decision

- `GET /api/runs/:runId/product?task=&path=` serves one file. `path` must equal
  an entry of the task's recorded `products`. The artifact allowlist (ADR 0040)
  does not change, and neither does what ADR 0036 decides about links.
- The bytes come from the task's recorded `commit`, through `git.FileAtCommit`:
  `ls-tree` for the mode and size, then `cat-file blob`. No commit, or one that is
  gone, is a 404 with a message. The run's branch is not used instead: later
  tasks may have changed the file there.
- Over 10 MB is a 413, `product_too_large`, decided before the content is read.
- PNG, JPEG, GIF and WebP are served as images when the first bytes match the
  extension. A fixed list of text extensions is `text/plain` when it is valid
  UTF-8 without NUL. Everything else is an `application/octet-stream` attachment.
- The page fetches the bytes with its header and shows an image through a blob
  URL. The Content-Security-Policy gains `img-src 'self' blob:` and nothing else.
  A blob URL has the panel's origin, so only the four image types get one with
  their type. A download is typed `application/octet-stream`.
- The Run view keeps one product list, for the selected task, across redraws. It
  revokes its URLs when the selection or the run changes or the view closes.

## Consequences

- A product stays viewable as reviewed after the checkout changes, until git
  drops the commit.
- With `commit_per_task: false` the panel can only name the files.
- An SVG is never drawn, even a harmless one.
- The widened policy goes out on every response, as the headers always have, not
  only with the page.
- An image is held in memory by the server and by the page while it is shown.

## Alternatives considered

- **The token in the image's URL**: it would end up in copied links, and needs an
  exception to ADR 0038.
- **Reading the worktree or checkout**: it may hold something nobody reviewed.
- **Serving SVG as an image under a sandbox policy**: one missed header would run
  a model's script on an origin that can start commands.
- **A `data:` URL**: a third larger, and nothing to revoke.
