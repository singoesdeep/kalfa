# 0339. A replan may not change a task's kind, output, criteria, size or headings, and a new task is held to the blocked task's

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context

Plan tasks gained `kind`, `output`, `criteria`, `size` and `headings`
(docs/BEYOND-TESTS.md B1, B3). A replan must not turn a non-build task into a
build task, move its output, or weaken or drop its criteria. The existing
protection has two strengths: `acceptance` may change when the change is
declared, `gates` and `review` may not change at all. The replan prompt could
not be changed to explain a new rule. It was also open what a task under a
new id is compared with, and what "move" means for a default output, which is
derived from the id and, for research, the title.

## Decision

`sameProduct` in `internal/planning/replan.go` refuses any change, declared or
not, as `sameChecks` does for `gates` and `review`:

- `criteria`, `size` and `headings` must be equal. Whether a reworded
  criterion is weaker is not something Kalfa can judge.
- `kind` is compared with absent read as `build`.
- `output` is compared as `ProductPath()`. A remaining task whose new title
  would move its default research path is refused; it must keep the title or
  set `output` to the old path.
- A task with a new id is held to the task that blocked, as for `gates`. When
  neither has an `output`, the default following the new id is accepted.

The error names the fields and gives the JSON to use, because it is the only
place the planner learns the rule. A respelled `kind` or `output` that means
the same still has to be declared as an `edit`.

## Consequences

- A blocked product task cannot be rewritten into something easier to pass.
- A task blocked by an impossible criterion can only be dropped by a replan,
  not repaired. A person has to change the plan.
- Splitting a product task gives every part the full criteria and the same
  explicit `output`, so a split is rarely useful.
- When a build task blocks, the replan cannot add a research or document
  task, and when a product task blocks it cannot add a build task. If the
  planner is taught to emit kinds during a replan, this needs to be revisited.
- A declared `drop` of a remaining product task is still allowed. When a build
  task blocked, the replan can also `add` a build task in its place. Both are
  visible in the revision's changes, and `gates` has the same gap.

## Alternatives considered

- **Treat the fields like `acceptance`** (allowed when declared): a declared
  edit could then drop a criterion, which the task forbids.
- **Allow added criteria**: cannot weaken a task, but gives a rule harder to
  state in one error line, for a case no planner has needed.
- **Hold only the tasks named in a rewrite's or split's `into`**: a planner
  could then drop the product task and `add` a build task in its place.
