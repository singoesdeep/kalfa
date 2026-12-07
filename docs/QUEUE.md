# A queue of goals, a configurable planner, and cleaning up after runs

`kalfa auto` (docs/AUTOPILOT.md) keeps one plan going until it converges. It
still stops there: the next feature needs a person to write a goal, run
`kalfa plan`, read the plan and start the next chain. And the planner itself
is hard-wired to claude, so the night the claude CLI's login expired every
replan failed and `kalfa plan` could not run at all. Meanwhile every run
leaves a full worktree, with its `node_modules`, and every attempt's
artifacts, and nothing ever deletes them.

This spec closes those three gaps.

## Ground rules

- No new dependencies. Node ≥ 20, TypeScript, the existing modules.
- Old state and old configs keep loading; every new setting is optional.
- Nothing here pushes, merges into the user's branch, or edits the user's
  checkout. A queue works on `kalfa/<run-id>` branches like everything else.
- Every new command has `--help`, a README command-table row, and tests;
  `tests/operator-docs.test.ts` keeps passing.

## Q1. The planner is configurable

`src/plan/generate.ts` builds the planner with `provider: 'claude'` fixed.
`kalfa plan`, `kalfa spec`, replanning after a block, and (below) the queue
all depend on it.

- New optional `agents.planner` in `kalfa.yaml`, same schema as the other
  agents. Without it, the planner is what it is today (claude, read-only by
  disallowed edit tools, 40 turns, 15 minutes), with `--model` still applied.
- A codex planner runs with `sandbox: read-only` forced, whatever the config
  says, and gets the same prompts; its answer is read the way the codex
  reviewer's is (`--output-last-message`), and the plan JSON is extracted and
  validated exactly as today, including the repair retries.
- `kalfa doctor` reports the planner's provider and whether its CLI is on
  PATH.
- Replanning after a block uses the configured planner.
- A provider failure from the planner (docs/AUTOPILOT.md A0) is reported as
  such: `planner unavailable: <provider>: <message>`, not as "did not produce
  a valid revision".
- Tests with the stubbed provider: the codex planner gets read-only whatever
  is configured; plan, spec and replan all use `agents.planner` when set; the
  default is unchanged when it is not.

## Q2. A queue of goals the autopilot works through

### The queue file

`kalfa.queue.json` at the repository root, committed like the plan:

```json
{
  "version": 1,
  "goals": [
    { "id": "G1", "goal": "Add kalfa gc ...", "spec": "docs/GC.md", "status": "pending" }
  ]
}
```

- `id` is `G<n>`, unique. `goal` is the sentence the planner gets. `spec` is
  optional: a repository path to a document the planner must follow (it is
  named in the planning prompt and the planner reads it).
- `status`: `pending`, `running`, `done`, `failed`, `skipped`. A goal that is
  no longer pending also records `chainId`, `finalBranch`, `endReason`,
  `costUsd`, `startedAt`, `finishedAt`, and for `failed` a `reason`.
- Schema-validated with zod; a malformed file is refused with the path and
  the problem, never rewritten.

### Commands

```
kalfa queue add "<goal>" [--spec <path>]   append a pending goal
kalfa queue list [--json]                   show the queue
kalfa queue remove <id>                     remove a pending goal
kalfa queue skip <id>                       mark a pending goal skipped
```

None of them call an agent or run git.

### `kalfa auto --queue`

Works through the queue, one goal at a time, without waiting for anyone:

1. If `kalfa.plan.json` holds a plan that has not run, run it first as an
   ordinary chain (that is how a queue starts from a hand-made plan); this
   is optional, `--queue` with no plan simply starts with the first goal.
2. Take the first `pending` goal and mark it `running`.
3. **Plan it** with the configured planner, non-interactively (no interview;
   whatever the goal leaves open becomes the builder's ADRs, as the contract
   already says). The planner works in a worktree of the branch the goal
   builds on (see 5), read-only. The plan is validated; on an invalid plan
   after the existing repair retries, or a planner provider failure, the goal
   is `failed` with the reason and the queue moves on (a provider failure
   that is fatal ends the queue instead: nothing else can be planned).
4. The plan is committed on that branch (`kalfa: plan goal <id>`), together
   with the queue file update, and an autopilot chain runs it exactly as
   `kalfa auto` does, starting from that commit.
5. Goals **stack**: each goal builds on the final branch of the previous
   goal's chain (the first builds on the user's `HEAD`). The final branch of
   the last goal holds everything; the report says so.
6. When the chain ends, the goal records its end reason and branch. Chains
   that end `converged`, `max_rounds`, `stalled` or `cost` count as `done`;
   anything else is `failed`. On `interrupted` or `provider_unavailable` the
   queue stops (resumable); on anything else it moves to the next goal.
7. The queue stops when no goal is pending, on `--max-goals <n>`, or on
   `--max-cost <usd>` for the whole queue.

The queue file the user has checked out is never edited. Progress lives in
the copy committed on the stacked branches and in `.kalfa/queue/<queueId>.json`
(same atomic-write and resume rules as chain state). `kalfa auto --queue
--resume` continues an interrupted queue.

### Report and status

- `.kalfa/queue/<queueId>/REPORT.md` when the queue stops: one line per goal
  (status, rounds, cost, end reason), the final branch and how to take it,
  then each chain's report linked.
- `kalfa status` adds `queue <queueId> · goal <id> (<n> of <m>) · <phase>`
  while a queue runs; `status --json` adds a `queue` object.
- Journal: `queue_start`, `queue_goal` (goal id, phase: planning, running,
  done, failed), `queue_end` (reason, goals done/failed, cost, final branch).
- `notify.command` runs once at queue end with event `queue_end`.

### Panel

- The command catalog gets `queue add` and `auto --queue` (dangerous,
  confirmed, detached like `run`).
- A Queue view lists the goals with their status, branch and cost, and links
  each goal's chain report; served from `GET /api/queue` with the same path
  confinement as every other read. Same rules as the rest of the panel: no
  innerHTML, no network, no new dependencies, design tokens only.

### Tests

Stubbed agents against a real git repository in a temp directory: two goals
run in order, stacked, each planned on the previous goal's branch, the user's
checkout untouched; an invalid plan fails its goal and the next one runs; a
fatal provider failure stops the queue and `--resume` continues it; `queue
add/list/remove/skip` round-trip the file; a malformed queue file is refused.

## Q3. `kalfa gc`

Every run leaves a worktree (plus one per parallel task under
`<run>.tasks/`), each with whatever `isolation.setup` installed, and every
attempt's artifacts under `.kalfa/runs/`. On this repository that is several
gigabytes after a few nights.

```
kalfa gc [--keep <n>] [--older-than <days>] [--artifacts] [--yes] [--json]
```

- Without `--yes` it only lists what it would remove and how much space that
  frees; nothing is deleted.
- Candidates: worktrees (run and task) of runs that are finished and not the
  current run, not held by a live lock, and not part of an unfinished chain
  or queue. `--keep <n>` (default 3) keeps the newest n finished runs;
  `--older-than <days>` limits removal to runs finished before then.
- Removal uses `git worktree remove --force` on the path and then
  `git worktree prune`; a worktree with uncommitted changes is skipped and
  listed as such unless it is a task worktree of a finished run. Branches are
  never deleted.
- `--artifacts` also removes `.kalfa/runs/<id>/artifacts/` for the same runs;
  the run's `state.json` stays so chain costs and history keep working.
- Every path is checked to be inside the configured worktree root or the
  state directory before anything is removed, after resolving links; a path
  that resolves elsewhere is skipped and reported.
- Optional `isolation.gc` in `kalfa.yaml` (`keep`, `older_than_days`,
  `artifacts`) supplies defaults, and `kalfa auto` runs the same collection
  (with `--yes` semantics) at chain and queue end when `isolation.gc.auto:
  true` (default false).
- Tests: dry run deletes nothing; `--keep` and `--older-than` select the
  right runs; the current run, a locked run and a run in an unfinished chain
  are never touched; a dirty run worktree is skipped; artifacts removal keeps
  state.json; a path that resolves outside the roots is refused.

## Q5. Two autopilot rough edges seen in real use

- **The configuration is read once per invocation.** `src/cli/auto.ts`
  calls `loadConfig` once and hands the result to every round. When the
  claude CLI's login expired mid-chain, switching the builder in
  `kalfa.yaml` did nothing until the chain was stopped and resumed. Each
  round (and, for Q2, each goal) reloads `kalfa.yaml` from the checkout
  before it starts. A file that no longer loads keeps the previous
  configuration, prints `kalfa.yaml no longer loads: <problem>; keeping the
  configuration the chain started with`, and journals it. The command-line
  settings (`--max-rounds`, `--fix-severity`, `--max-cost`) still win over
  the file. Test: a chain whose second round sees an edited builder uses it;
  a broken file mid-chain keeps the old one and says so.
- **Resume prints a misleading end line.** A chain resumed with
  `kalfa auto --resume` was seen printing an `ended · interrupted` line
  while it went on running (find where it comes from: the previous
  session's `auto_end`, or a round's run summary). A resume prints
  `resuming chain <id> at round <n> (<phase>), last stopped: <reason>`
  instead, and only an `auto_end` emitted by this invocation is rendered as
  an end. Test: resuming an interrupted chain prints the resume line and no
  end line before the round starts.

## Q6. Residual findings of chain 20261206-001551

The chain that fixed the previous findings stopped at its round limit with
four open, recorded in `kalfa.findings.json` under these ids. Handle each as
a follow-up does (verify, fix with a regression test or reject with an ADR,
update the ledger entry):

- `20261207-095021:F6.2:1` (major) — `src/panel/ui/js/views/history.js`:
  History hides landing logs when the journal has an attempt start but no
  landing result (a killed runner).
- `20261207-095021:F6.3:1` (major) — `tests/auto.test.ts`: the spaced-plan
  test passes without the fix; the fixture's parent never contains `%`.
- `20261206-153903:F1.5:3` (minor) — `src/followup/followup.ts`: literal NUL
  bytes in the source make ripgrep treat it as binary.
- `20261206-153903:F1.8:2` (minor) — ADR 0096 overstates what the stop
  acknowledgement TTL does.

## Q4. Documentation

README sections for the planner setting (near Configuration), the queue
("Leaving a list of goals overnight", after the autopilot section), and
`kalfa gc` (near *Known limitations*, replacing "Worktrees are never pruned"
and "Artifacts are never pruned" with what gc does and does not do). Command
table rows for `queue` and `gc`.
