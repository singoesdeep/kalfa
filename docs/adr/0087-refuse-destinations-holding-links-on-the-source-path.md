# 0087. Refuse a panel asset destination that holds a link on the way to the source

- **Status:** accepted
- **Task:** F1.1
- **Reversal cost:** trivial

## Context
Review finding `20261206-001551:P1.3:1` showed that the overlap guard from ADR 0065 compares only the endpoints. With `alias -> real` and `real/ui -> assets`, copying `alias/ui` to `real` passes both the lexical and the resolved comparison (`assets` and `real` are disjoint), yet removing `real` deletes the `real/ui` link the source is reached through. The copy then fails with the destination already gone. The finding asked for a check, but not how far to follow link chains or what counts as "traversed".

## Decision
Keep both checks from ADR 0065 and add a third in `scripts/copy-panel-assets.mjs`: walk the supplied source path one component at a time from its root, following each symlink or junction hop by hop (`lstatSync` + `readlinkSync`, the target resolved against the link's directory, at most 64 hops), and record every location visited, including each link itself and each link in a chain. Refuse with the existing `overlaps source` error, before anything is removed, if any recorded location lies within the supplied or the resolved destination. A failed `lstat`/`readlink` during the walk aborts the script before removal, as ADR 0065 does for other lookup failures.

## Consequences
A destination can no longer be removed when it contains anything the source path runs through. The walk does not expand Windows 8.3 short names, so it relies on the other two checks for those spellings. It also refuses some layouts that would have worked: for example, a destination holding a link that the source path follows to a location outside the destination. Like ADR 0065, the check assumes the paths do not change between validation and removal.

## Alternatives considered
Comparing only `realpath` of each source prefix misses intermediate links in a chain, such as `x -> dest/inner -> assets`. Copying to a temporary directory and swapping it into place would avoid the failed copy but would still delete the source link. Rejecting every source reached through a link would also block safe aliased checkouts.
