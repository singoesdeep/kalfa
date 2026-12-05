# 0055. Confine generated writes at their destination

- **Status:** accepted
- **Task:** A2
- **Reversal cost:** moderate

## Context
An isolated run can start in a verified worktree and still encounter links in bookkeeping paths that were present at checkout or created by a task. A plan supplied to an isolated run can also start outside its worktree.

## Decision
At the bookkeeping writers, require ordinary directories along the path and an absent or singly linked regular output file. Refuse linked destinations without changing the links or their targets. Apply the same rules to autopilot follow-up output and check lane directories before creation, recovery, or removal. Save isolated replans at their worktree-relative path when available, at the checkout-relative path for a plan from the main checkout, or under the input plan's basename for an external plan.

## Consequences
A linked bookkeeping destination stops the invocation and leaves the worktree available for inspection and resume. This also applies to links that point inside the worktree. The checks cover existing links and changes made between runner steps. They do not provide a filesystem sandbox for agent commands or protection against a process racing the check and the filesystem call.

## Alternatives considered
A startup scan misses links created during a run. Replacing a linked file would discard a worktree entry and would still leave linked directories to handle. Refusing the write keeps the worktree as evidence.
