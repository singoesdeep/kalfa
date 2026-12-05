# 0054. Resolve worktree paths through existing ancestors

- **Status:** accepted
- **Task:** A2
- **Reversal cost:** trivial

## Context
Autopilot checks worktree destinations before Git creates them. A configured isolation path can name a directory junction or symlink that redirects to the user's checkout. Resolving the complete path fails while the run directory is absent, and a lexical comparison can miss the redirection.

## Decision
Use the shared workspace containment check at chain planning and again before preparing the worktree. Canonicalize each path by resolving its nearest existing ancestor with the native filesystem API and appending the missing components. Treat unreadable paths and dangling links as errors because their destinations cannot be verified.

## Consequences
Autopilot can use an isolation path reached through a link when the destination stays outside the checkout. The shared check can now surface filesystem errors that it previously hid. The check observes the destination at the time it runs, so changing a path concurrently with Git's worktree creation remains outside its guarantee.

## Alternatives considered
Rejecting every linked ancestor would rule out isolation directories that safely redirect to another drive. Checking only after creation would allow Git to write inside the checkout before detecting the problem.
