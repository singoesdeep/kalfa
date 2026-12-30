# 0363. Codex gets the first ten images, and gate screenshots come first

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
[0348](./0348-claude-reaches-given-files-through-add-dir-and-codex-gets-only-its-images.md)
gives codex one `--image` per image, without a limit. The task sets a limit of
10. The code that attaches images (`internal/agents`) and the prompt that tells
the reviewer about it (`internal/prompts`) both need the number, and the reviewer
has to learn which images were left out. `docs/VISUAL.md` V2 speaks of the newest
attempt's images first; only the current attempt's are ever given.

## Decision
This adds to 0348; the rest of it stands.

- `codexImageArgs` attaches the first `prompts.MaxAttachedImages` (10) images, in
  the order given. claude is not capped: it opens images by path.
- The constant is in `internal/prompts`, which `internal/agents` now imports, so
  the prompt and the arguments cannot disagree.
- A design's gate screenshots precede the product's own files in what the
  reviewer is given, so they are the ones attached first.
- The prompt states the cap for every reviewer and does not mark which images
  were attached. An image that could not be opened makes the criteria that depend
  on it `cannot tell`.

## Consequences
- The reviewer's command line stays short however many screenshots a gate makes.
- A codex reviewer that cannot open the eleventh image by its path answers
  `cannot tell`, which blocks the task. A plan with many pages is better split.
- With ten or more screenshots, none of the product's own images is attached.
- `internal/prompts` may not import `internal/agents`.

## Alternatives considered
- **Two constants, one per package**: they could drift, and the prompt would then
  be wrong about what the reviewer sees.
- **Capping in the review or the runner**: it would also limit claude.
- **Failing an attempt with more than ten images**: the others can still be
  opened by path.
