# Autopilot: `kalfa auto`

Kalfa was built to be left running overnight. In practice it stops far too
early. A run finishes, the reviewer leaves 20 or 40 non-blocking findings, and
then everything waits for a human to type `kalfa followup`, split the biggest
task by hand, commit, and start the next run. Every round of this repository's
own development needed that. This spec removes the human from that loop.

`kalfa auto` runs a plan, then keeps following up its review findings, round
after round, on its own branch, until the work has converged or a limit says
stop. It never waits for anyone. When it stops it writes a report that says
what happened, what is left, and why it stopped.

## Ground rules

- **No new dependencies.** Node ≥ 20, TypeScript, the existing modules.
- **Do not rework the runner.** `src/runner/runner.ts` is 2,800 lines and well
  tested. The autopilot is a new module, `src/auto/`, that calls the existing
  run and followup entry points. Small, named seams in existing code are fine
  (an option, an exported function); restructuring is not.
- **Old state must keep loading.** A run started by the current release must
  resume under the new one. `tests/fixtures/state/` must still load and resume.
  New fields are optional.
- **The autopilot never pushes, merges into the user's branch, or touches the
  user's checkout.** Every round works in worktrees on `kalfa/<run-id>`
  branches, exactly like `kalfa run`. Its own commits (the ledger and the
  follow-up plan) are made on the previous round's run branch, never on the
  branch the user has checked out.
- **Every stop is explained.** There is no path out of the loop that does not
  write the report and journal an `auto_end` event with a reason.

## A0. A provider that cannot be reached pauses or stops the run; it never blocks tasks

Observed on this repository, the night this spec was written: the claude
CLI's login had expired. Every builder call ended in about three seconds,
costing $0, with the result text `Failed to authenticate: OAuth session
expired and could not be refreshed` (`is_error: true`,
`terminal_reason: "api_error"`). Kalfa read each one as a failed attempt,
spent all three attempts of four tasks in sixty seconds, blocked them, and
stopped on the consecutive-block rule. Nothing was wrong with the tasks. The
same thing happens when a usage limit is reached or the API is overloaded,
and overnight it ends the night.

- A **provider failure** is recognised from the agent's own output, not
  guessed: for claude, a result with `is_error: true` whose text or
  `terminal_reason` says authentication failed, a usage or rate limit was
  reached, the API was overloaded, or an API error with a 5xx or 429 status;
  for codex, the equivalent messages on stderr or in its JSONL events with no
  completed turn. Keep the patterns in one exported table with a test per
  pattern, built from real messages (the one above is real).
- Provider failures are split in two kinds:
  - **transient** (rate limit, overload, 5xx, network): the call is retried
    after a wait (1, 2, 5, 10, then every 15 minutes) for at most
    `policy.provider_wait_minutes` (new setting, default `180`). When the
    message names a reset time, wait until then instead, within the same
    bound.
  - **fatal** (authentication, invalid credentials, missing CLI): no retry.
- Neither kind counts as an attempt, a block, or toward
  `abort_after_consecutive_blocks`. Waiting spends nothing.
- When a transient wait runs out, or the failure is fatal, the run **stops**
  the way a cost ceiling stops it: in-flight tasks are left to resume, nothing
  is marked blocked, and the run ends with the stop reason
  `provider unavailable: <provider>: <first line of the message>`.
  `kalfa status` shows that reason and the resume command. The notify command
  runs with event `failed`.
- Every wait and every stop is journaled (`provider_wait`,
  `provider_unavailable`) and printed on the run's console in one line each.
- Tests with the stubbed provider: an auth failure stops the run with every
  task still pending and nothing blocked; a transient failure followed by
  success costs no attempt; a transient failure past the bound stops the run;
  a reset time is honoured (with an injected clock, no real sleeping).

## A1. Follow-up tasks are split to a size one task can finish

`kalfa followup` groups open findings into one task per source area (the
first two path segments). On a large area that makes one enormous task: this
repository produced a `src/panel` task with 30 findings, which cannot finish
inside `max_task_cost_usd` and `max_turns`. A human split it by hand twice.

- New setting `policy.followup_max_findings_per_task`, integer ≥ 1, default
  `6`.
- After grouping by area, an area with more findings than that is split into
  several tasks. Findings that name the same file stay in the same task.
  Files are packed into tasks in path order, filling each task up to the
  limit; a single file with more findings than the limit becomes its own task
  (it is not split further, since two tasks editing one file conflict).
- Task ids stay `F<round>.<n>`, numbered in order. A split task's title names
  its area and a part, e.g. `Review findings in src/panel (part 2 of 4, 6)`.
- Dependencies keep working the way they do now: a task depends on every
  earlier task that lists one of the same files.
- The "Challenges to earlier decisions" task is unchanged and still last.
- `kalfa followup`'s printed summary is unchanged in shape; it simply lists
  more tasks.
- Tests: an area with 30 findings across 9 files, limit 6, yields tasks of at
  most 6 findings except a single over-full file; same-file findings are never
  separated; deps between parts that share files are present; the default
  applies when the setting is absent; an existing config without the key
  still loads.

## A2. The autopilot engine (`src/auto/`)

### Configuration

A new optional top-level section in `kalfa.yaml`, with these defaults:

```yaml
autopilot:
  fix_severity: major      # blocker | major | minor: the lowest severity worth another round
  max_rounds: 6            # follow-up rounds after the first run
  stall_rounds: 2          # stop after this many rounds in a row that did not reduce open findings
  max_cost_usd: null       # the whole chain; null falls back to policy.max_chain_cost_usd, then no cap
```

A config without the section loads and gets the defaults. `kalfa validate`
prints the autopilot settings in one line.

### The loop

`runAutopilot(opts)` in `src/auto/`:

1. **Round 0** is an ordinary run of the given plan, started exactly as
   `kalfa run` starts one (same lock, same worktree, same branch naming, same
   state), from the user's `HEAD`.
2. When a run ends, the engine decides whether to continue (see *Stop rules*).
3. To continue, it runs the followup logic for the run that just ended. The
   ledger (`kalfa.findings.json`), the findings list
   (`docs/review/findings-<runId>.md`) and the plan (`kalfa.plan.json`) are
   written **into that run's worktree**, not the user's checkout, and
   committed there on the run's branch with the message
   `kalfa: follow up review findings of run <runId>`. Run state is still read
   from the main checkout's `.kalfa/`. The followup code gets whatever small
   seam it needs to write to one directory while reading state from another;
   the existing `kalfa followup` command keeps its behaviour.
   `policy.max_followup_rounds` does not stop the autopilot; `autopilot.max_rounds`
   governs instead (pass it through as the round cap).
4. The next round is a new run whose worktree and branch start from the
   previous run's branch tip (`startPoint` in `src/runner/workspace.ts`), with
   `parentRunId` set as followup already does. Branches therefore stack:
   `kalfa/<run-1>` ← `kalfa/<run-2>` ← … and the last branch holds all of it.
5. Repeat.

### Stop rules

Checked after every run, in this order; the first that applies ends the chain
with that reason:

| reason | when |
|---|---|
| `interrupted` | the run was stopped (Ctrl-C, `kalfa stop`) or crashed |
| `provider_unavailable` | the run stopped because a provider could not be reached (A0) |
| `run_stopped` | the run ended early on its own: cost ceiling, chain ceiling, consecutive-block abort |
| `converged` | no open findings at or above `fix_severity` remain for this chain, and the round left no task blocked or skipped |
| `stalled` | a task the follow-up round retried was blocked or skipped again |
| `max_rounds` | `max_rounds` follow-up rounds have run |
| `stalled` | `stall_rounds` consecutive rounds each left at least as many open findings at or above `fix_severity` as the round before |
| `cost` | the chain's spend has reached `autopilot.max_cost_usd` (or `policy.max_chain_cost_usd`) |
| `followup_failed` | followup refused or threw (unreadable review, malformed ledger) |

Blocked tasks inside a run that otherwise finished do not stop the chain:
they are carried into the report and the run's findings are still followed
up, and they keep the chain from converging. The follow-up round retries
every task the round left blocked, and every task skipped behind one, under
its own id and ahead of the findings tasks, with the block reason (and where
the blocked work is parked) appended to its details; a follow-up round's own
findings tasks are not retried, because their findings stay open and are
planned again (ADR 0322). "Open findings for this chain" means ledger entries with `status: open`
whose `runId` is one of the chain's runs.

### Chain state and resume

- Chain state lives in `.kalfa/auto/<chainId>.json` (chain id: the first
  run's id): settings used, the ordered list of runs with their branch, status,
  cost and open-finding counts, the current phase, and the end reason once
  there is one. Written atomically after every transition.
- `kalfa auto --resume` continues the most recent unfinished chain: if its
  last run is unfinished it resumes that run exactly as `kalfa run --run-id`
  does; if that run finished but the followup was not committed, it does the
  followup; then the loop carries on. A chain with an end reason is not
  resumed; say so and exit 1.
- Journal events, appended to `.kalfa/journal.jsonl` like every other event:
  `auto_start` (chainId, settings), `auto_round` (chainId, round, runId,
  branch, parentRunId), `auto_followup` (chainId, runId, open counts per
  severity, tasks planned), `auto_end` (chainId, reason, rounds, costUsd,
  finalBranch), `auto_recovered` (kind, chainId or queueId, found, resumed:
  what `kalfa auto --resume --if-needed` judged, ADR 0319). `kalfa status`
  and `status --watch` describe them in one
  line each. A round whose start finds that `kalfa.yaml` no longer loads
  journals `config_reload_failed` (path, problem) and keeps the previous
  configuration (ADR 0142).

### The report

When the chain ends, for any reason, the engine writes
`.kalfa/auto/<chainId>/REPORT.md` and prints its path. It is written for
someone who was asleep:

- One line up top: the end reason in plain words, rounds run, total cost,
  and the final branch.
- How to take the result: `git log --oneline <user's base>..<final branch>`,
  `git diff <base>...<final branch>`, and `git merge <final branch>`.
- A table of rounds: run id, branch, tasks done/blocked, findings raised,
  findings fixed and rejected, cost.
- Blocked tasks, each with its reason and where its work is parked.
- Residual findings still open, grouped by severity, each with id, file:line
  and message.
- Tasks that modified tests or other protected paths, per round, so they are
  read first.

The notify command (`notify.command`) is run once at chain end with event
`auto_end` and the chain summary as JSON on stdin, in addition to whatever the
individual runs already send.

### Tests

The engine is tested with the agents stubbed, against a real git repository in
a temp directory, the same way the runner tests are. At least:

- a chain that converges after one follow-up round: two runs, stacked
  branches, the follow-up commit is on the first run's branch, the user's
  checkout and branch are untouched, the report says `converged`;
- `stalled`, `max_rounds`, `cost` and `run_stopped` each end the chain with
  that reason and a report;
- findings below `fix_severity` do not cause a round and appear as residual;
- a large area is split per A1 inside the chain;
- resume after an interruption between a run's end and its followup commit,
  and resume of an interrupted run inside a chain;
- an ended chain refuses `--resume`;
- old state fixtures still load.

## A3. The `kalfa auto` command

```
kalfa auto [-c <config>] [-p <plan>] [--resume] [--max-rounds <n>]
           [--fix-severity <blocker|major|minor>] [--max-cost <usd>] [-v] [--jsonl]
```

- Flags override the config section for this chain only and are recorded in
  the chain state.
- Output is the same prose `kalfa run` prints, with a header line per round
  (`round 2 · run <id> · from kalfa/<parent>`) and the report path at the end.
- Exit code: `0` for `converged`, `max_rounds`, `stalled` and `cost` (the
  chain did what it was asked and stopped on a limit); `1` for
  `followup_failed`, `provider_unavailable` and `run_stopped`; `130` for `interrupted`.
- `kalfa status` shows, when the most recent run belongs to a chain, one
  extra line: `autopilot <chainId> · round <n> of at most <max> · <phase>`;
  `status --json` adds an `autopilot` object.
- `kalfa stop` stops the chain too (the run and the autopilot are one
  process). The chain records `interrupted`.
- The README command table gets a row; `kalfa auto --help` describes every
  flag.

## A4. The panel

- The command catalog (`src/panel/commands.ts`) gets `auto`, with the same
  treatment as `run`: a dangerous action that needs confirmation, spawned
  detached, logging to `.kalfa/panel/auto-<ts>.log`. Options: max rounds, fix
  severity, max cost, resume.
- The Run view shows, when the current run is part of a chain, the chain id,
  the round and the latest `auto_*` event, and links the report once it
  exists. The read API serves the chain state and the report
  (`GET /api/auto` for the latest chain, `GET /api/auto/:chainId/report`),
  with the same path confinement every other file read has.
- Tests in the style of the existing `tests/panel-*.test.ts`.

## A6. A reviewer that never converges does not throw green work away

Observed while building this very feature: task A2 passed every gate on all
three attempts. Each time the reviewer raised one new blocker, never one it
had raised before (all about writes through symlinks or junctions inside
Kalfa's own directories). Kalfa recognised the pattern — `reviewer not
converging` (`src/review/convergence.ts`) — and still blocked the task, parked
its work on a `-blocked` branch and skipped three dependent tasks. A human
had to merge the parked work by hand the next morning. Unattended, that is a
night lost.

- New setting `policy.on_review_churn`: `block` (today's behaviour, the
  default) or `land`.
- With `land`, when a task ends in the non-convergence state (gates passed on
  every attempt, every review blocked on findings that were all new), the
  last attempt's work **lands** like a passing task instead of being parked:
  committed on the run branch, gates already green. The task's status is
  `done`, and the board marks it `landed over review` with the count of
  unresolved blocking findings, so it is read first in the morning.
- The blocking findings of every attempt stay in their `review.findings.json`
  and are picked up by `kalfa followup` (and therefore by the autopilot)
  exactly like non-blocking ones; their severity is kept. A blocker landed
  this way makes the autopilot run at least one more round, whatever
  `fix_severity` says.
- Dependents run as usual.
- Journal `task_landed_over_review` (taskId, attempts, findings), and TASKS.md
  gets a *Landed over review* section naming each such task, its findings
  and the evidence directory.
- Anything other than that exact state (a gate failed on any attempt, or a
  review repeated a finding from an earlier attempt) still blocks as today.
- This repository's `kalfa.yaml` sets `on_review_churn: land`.
- Tests: with `land`, a stubbed reviewer that blocks on a new finding every
  attempt while gates pass leaves the task done, its work committed, its
  dependents run, and the findings in the follow-up ledger; with `block`
  nothing changes; a repeated finding or a failed gate still blocks under
  `land`.

## A5. Documentation

- README: a section "Autopilot: leaving it overnight" after *Following up
  review findings*: what it does, the stop rules table, the report, resume,
  the config section, and what it will not do (push, merge into your branch).
- Update *Known limitations*: the `followup` coarse grouping item is replaced
  by what the split does and does not do; add the autopilot's own limits
  (stacked branches have to be merged by you; a reviewer that never runs out
  of findings stops the chain on `stalled` or `max_rounds`, not on
  `converged`).
- `docs/adr/` records for the decisions the builder makes.

## Non-goals

- Pushing, opening pull requests, or merging. The autopilot leaves a branch.
- Planning new work. It follows up the plan it was given; a queue of goals is a
  separate feature.
