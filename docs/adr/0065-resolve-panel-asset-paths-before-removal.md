# 0065. Resolve panel asset paths before removal

- **Status:** accepted
- **Task:** P1.3
- **Reversal cost:** trivial

## Context
The panel asset copy script removes the destination before copying. A junction or symlink can hide overlap from its lexical guard. Review finding `20261205-001619:F1.2:1` calls for checking resolved paths before removal. The build also needs to accept missing destinations, so a failed path lookup needs an explicit rule.

## Decision
Keep the lexical guard and also compare the source and destination after native filesystem resolution. Apply the nearest-existing-ancestor rule from ADR 0054 to the destination and append its missing components in order. Abort before removal if a path lookup fails for any other reason, including a dangling link. Keep the resolution in the standalone script so it can run directly from a checkout.

## Consequences
Fresh builds can create a destination through a linked parent when the resolved paths are disjoint. An unreadable path or dangling link stops the build before cleanup. The check assumes the paths remain stable between validation and removal.

## Alternatives considered
Using the original destination string after a failed lookup would miss overlap through a linked parent on a fresh build. Refusing every aliased parent would also reject destinations that safely resolve outside the source.
