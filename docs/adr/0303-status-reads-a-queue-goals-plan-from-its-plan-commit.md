# 0303. `kalfa status` reads a queue goal's plan from its plan commit, and an explicit `--plan` overrides every other plan source

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
`kalfa status` picks the plan it reports against in `statusPlan`
(`internal/cli/status.go`): the run's active plan revision, then for a follow-up
round `kalfa.plan.json` at the round's start point, then `chain.PlanPath` when the
run belongs to a chain, and `--plan` only when it does not. That is the
TypeScript's order (`src/cli/status.ts`).

For a queue goal, `chain.PlanPath` is `<planning worktree>/kalfa.plan.json`
(`internal/queue/engine.go`), and the queue removes that worktree. Status then
printed `run <id> exists but kalfa.plan.json could not be read — pass --plan` and
exited 1. Passing `--plan` did not help, because the chain's path always won
(docs/HANDOFF.md, H3b).

The queue commits the goal's plan as `kalfa.plan.json` in a commit whose subject is
`kalfa: plan goal <goalId>`. It then starts the chain from that commit, which
autopilot stores as `ChainState.BaseCommit`. Whether the user passed `--plan`
cannot be read from its value, because the option has a default.

## Decision
This deliberately diverges from the TypeScript status:
- `statusOptions.PlanExplicit` is set in `cmd_status.go` from
  `inv.Source("plan") == "cli"`. When it is true, `statusPlan` reads only
  `--plan`'s path. It skips the active plan, the follow-up start point and the
  chain's plan path. A read error is returned with no fallback, so the existing
  message names that path.
- When it is false, the order stays the same. There is one addition: if the run
  belongs to a chain, `chain.PlanPath` cannot be read, and
  `git show -s --format=%s <chain.BaseCommit>` starts with `kalfa: plan goal `,
  status reads `kalfa.plan.json` from that commit and parses it as the follow-up
  branch does (a shared helper, `committedPlan`). If the subject does not match,
  or any git call or the parse fails, the original `LoadPlan` error is returned.
  The output is then the same message with exit code 1 as before, never a git
  error.
- `--json` loads no plan and is unchanged. `--watch` (`statusWatch`) still loads
  its optional plan from `--plan` alone. It is out of scope and left as it was.

## Consequences
A finished or interrupted queue goal's status is readable without the planning
worktree, and `--plan` is a real escape hatch for any other case. Text output
from Go now differs from the TypeScript's in exactly those two situations. No
parity golden covers them, and none changed.

The fallback depends on the queue's commit subject. If the queue ever changes
`"kalfa: plan goal "+goal.ID`, this rule silently stops matching and status
returns the old message. The fallback runs git in `cwd`. Outside a repository it
fails quietly and returns the original error. An explicit `--plan` now also
overrides a replanned run's active revision, so a user who passes the original
plan file sees the run reported against it.

## Alternatives considered
- **`ChainState.Plan` (the round-zero snapshot).** Rejected: the decision is to
  report against the plan as committed, the same source a follow-up round uses,
  not a copy held in the chain file.
- **Search `git log` for the `kalfa: plan goal` commit.** Rejected: the base
  commit already is that commit, and a search could find another goal's plan.
- **Let `--plan` win only as a fallback after the chain's path fails.** Rejected:
  a user who names a plan explicitly should get that plan, and a silent
  fallback past an unreadable explicit path would hide a typo.
