# 0097. Walk link targets component by component on POSIX, lexically on Windows, and canonicalize every traversed parent

- **Status:** accepted
- **Task:** F2.1
- **Reversal cost:** trivial

## Context
ADR 0087 added a traversal check to `scripts/copy-panel-assets.mjs`: it records every location the source path passes through. Review findings `20261206-153903:F1.1:1` and `:2` showed two gaps in it. (1) The walk resolved each link target with `resolve(dirname(link), target)`, which collapses `..` lexically. POSIX resolves `..` physically, after following the component before it. With `src -> pivot/../ui` and `pivot -> dest/subdir`, the filesystem reaches `dest/ui`, but the guard checked a sibling `ui` and allowed `dest` to be removed. (2) Locations were recorded as spelled. A source that reaches the destination through its Windows 8.3 short name was recorded under the short name, so the guard never matched it against the destination's long name.

The findings did not say which `..` semantics apply on Windows. A probe on this machine (`src -> pivot\..\ui`, `pivot -> d\sub`) opened the sibling `ui`, not `d\ui`. Windows collapses `..` in a symlink target lexically.

## Decision
`traversed()` now walks a list of components from a starting directory, and the directory reached so far (`current`) is always link-free and canonical (`realpathSync.native`). This expands short names and folds case.
- A `..` component moves to `dirname(current)`. Because `current` is physical, this is POSIX `..` semantics.
- Each entry is recorded as `join(current, part)` before it is examined. For a plain directory, its `realpathSync.native` spelling is also recorded, and that spelling becomes the new `current`.
- A link is recorded under its canonical parent and its own name, and then followed.
  - On POSIX, the raw target's components are walked from the link's directory, or from `/` when the target is absolute.
  - On win32, the target is first resolved lexically against the link's directory, matching what Windows does, and then walked from its root.
- The comparison also uses `destEntry`: the canonical parent of the destination joined with the destination's own name. This catches a destination given by a spelling the traversal does not use, without following the destination when it is a link.

## Consequences
On POSIX, a recorded location is a place the kernel visits, including the intermediate links inside a target. On Windows, locations are compared under their long canonical names. Two parts are not expanded: a link's own name, which cannot be canonicalized without following the link, and a destination that is itself a link spelled with a short name. Both cases depend on the endpoint check from ADR 0065, which resolves the destination. Each directory on the path now costs one extra `realpath` call. The POSIX regression test is skipped on Windows and the 8.3 test is skipped elsewhere and on volumes without short names, so each platform's CI covers only its own half. Task F2.1 was developed on Windows. The POSIX half was checked by running the old and new script on that test's layout under WSL (Linux 6.18, Node 22): the old one removed `dest` and left `src` unreachable, and the new one refused and kept both. A backslash is split as a separator only on win32, because it is a legal filename character on POSIX. ADR 0087 still applies, and this record refines how the walk resolves a step. One statement in 0087's Consequences is no longer true: the walk now does expand Windows 8.3 short names for every directory it passes through.

## Alternatives considered
- Resolving `..` physically on every platform would make the Windows walk disagree with the filesystem and fail or miss locations.
- Recording both the lexical and the physical interpretation would `lstat` paths that do not exist.
- Comparing short names, by expanding the destination to its 8.3 spelling, has no Node API and would need a shell-out at build time.
