# Kalfa: fixes for weaknesses observed in the tohum runs

Kalfa was used to build tohum, a Rust QUIC v1 implementation, over three runs:
`20261201-095253`, `20261201-121027`, and the interrupted `20261201-152808`. Those runs
exposed six weaknesses. This document specifies the fix for each. Every task in
`kalfa.plan.json` points back to a section here.

## Ground rules for every task

- **Compatibility.** Run state from before this change must still load and resume. That
  includes the fixture `tests/fixtures/state/interrupted-run.state.json`, which is the real
  state of the interrupted tohum run with its paths sanitized. Any new field in run state,
  plan or config is optional and defaults to the old behaviour. Do not bump
  `schemaVersion` unless a migration is written and tested against that fixture.
- **No real side effects in tests.** Tests use temp directories, and injected `isAlive`,
  `kill` and clock functions. No test may signal, kill or inspect a real process other than
  one it spawned itself. No test may read or write a real `.kalfa/` outside a temp dir.
- **Paths.** Relative imports in `src/` end in `.js`. No new runtime dependencies.
- **Existing tests.** Never weaken or delete an existing assertion. When a behaviour
  change makes an existing test wrong, update its expectation in the same task and say
  why in the task report.

## W1. The builder contract does not require real regression tests

In tohum, the reviewer three times flagged a "regression test" that called a helper in
isolation and would still pass if the real code path regressed (G1, G17, G20).

**Fix.** Add a rule to `AUTONOMY_CONTRACT` in `src/prompts/contract.ts`. When a task fixes
a bug, add a test that fails before the fix and passes after it. The test must exercise
the real code path the bug lives on, not a helper or a copy of the logic. Add a matching
check to the review prompt: "a regression test that would still pass if the fix were
reverted" is a finding. Keep the contract's existing numbering style, and keep its
"never ask a question" wording intact.

## W2. `kalfa status` reports a dead run as "in progress", and there is no `kalfa stop`

The interrupted tohum run was stopped by killing more than 30 processes by hand. After
that, `kalfa status` still printed `in progress`, and the lock in `.kalfa/run.lock` still
named the dead pid 45632.

**Fix, part 1: liveness in `status`.**
- When the state has no `finishedAt`, read the lock and check its pid with
  `isProcessAlive` from `src/state/lock.ts`. The check must be injectable.
- If no live process holds the lock, `status` prints `interrupted` instead of
  `in progress`. It also lists the tasks still marked `running` as interrupted, and
  prints the resume command.
- `status --json` gains `"live": boolean`.
- `status --watch` keeps its current exit codes. Where it can already detect that the run
  died, it should also use the pid check.

**Fix, part 2: `kalfa stop`.**
- `kalfa stop` reads the lock. If the pid is alive, it ends that process and all of its
  descendants.
  - On Windows: `taskkill /PID <pid> /T /F`.
  - Elsewhere: SIGTERM to the process group, or each descendant, then SIGKILL after a
    grace period.
- It appends a `run_stopped` journal event, and removes the lock only when the pid is
  confirmed dead.
- It does not set `finishedAt`: a stopped run stays resumable with
  `kalfa run --run-id <id>`.
- Its output says which run was stopped, how many tasks were interrupted, and the resume
  command.
- If there is no lock, or the pid is already dead, it says so and exits 0 without
  killing anything.
- The process-killing part sits behind an injectable interface, and tests never kill real
  processes.

## W3. ADR renumbering at landing breaks references

When parallel lanes land, `renumberAdrs` in `src/runner/lanes.ts` renumbers a lane's new
ADRs. Today it rewrites only the ADR files themselves. As a result:

- source comments such as `(ADR 0011)`, tests and docs that the same lane changed keep
  the old number;
- the reviewer's findings, written before landing, cite the old number. In tohum a
  finding cited "ADR 0019" for a record that landed as 0021.

**Fix.**
1. At renumbering, also rewrite padded four-digit ADR references in every text file the
   lane added or modified relative to its base. Only rewrite occurrences that look like
   ADR references: `ADR 0007`, `ADR-0007`, `adr/0007-`, or a markdown link to
   `0007-<slug>.md`. Do not rewrite bare four-digit numbers in code.
2. Record the mapping in a journal event (`adrs_renumbered`, with task id and
   `{from, to}` pairs) and in that attempt's `decision.json` when artifacts are on.
3. Export a helper that applies such a mapping to a piece of text, so W4 can rewrite ADR
   references inside stored findings.

## W4. Non-blocking findings vanish: no follow-up command

With `blocking_severity: blocker`, major findings land silently and nothing carries them
forward. Twice, the operator hand-wrote a script that collected the last attempt's
`review.findings.json` per task into a findings document and a grouped plan.

**Fix: `kalfa followup [--run-id <id>] [--force]`.**

This command codifies that script. It calls no agents and spends nothing. The run
defaults to the most recent one.

1. For each task in the run, take the findings of its last reviewed attempt. Apply that
   task's ADR renumber map (W3) to the finding text.
2. Merge the findings into a committed ledger at `kalfa.findings.json` in the repo root.
   It is committed so that worktrees see it. Each finding gets a stable id
   (`<runId>:<task>:<n>`), `round`, `runId`, `task`, `severity`, `file`, `line`,
   `message`, and `status: "open"`. Re-running `followup` for the same run is idempotent.
3. Write `docs/review/findings-<runId>.md`, the human-readable list of the open findings
   from that run.
4. Write a new `kalfa.plan.json`.
   - Group findings into tasks by top-level source area: the first two path segments, so
     `crates/tohum-proto` or `src/runner`.
   - Chain tasks that share a file through `deps`, and fill each task's `files`
     accurately.
   - Each task's details carry the standard wording: verify each claim, fix with a
     regression test on the real code path or reject it with an ADR citing code, never
     weaken assertions.
   - Each task also says to set every handled finding's ledger status to `fixed`
     (naming the test) or `rejected` (naming the ADR).
   - The plan records `"parentRunId": "<runId>"`. Add an optional field to the plan
     schema for it.
5. If `kalfa.plan.json` exists, refuse and change nothing (no ledger, no findings doc,
   no plan) unless `--force` is given. There is no other test, heuristic or ownership
   check: no comparing task ids, goals, `parentRunId` or hashes. With `--force` it is
   overwritten. (Revised after run `20261201-223849`, where a heuristic "is this the
   parent run's plan" guard never converged in review.)
6. Print a summary: findings per severity, the tasks created, and the commands to
   validate, commit and run.

## W5. Follow-up rounds do not converge

tohum went from 45 findings to 22, and the 22 were mostly gaps in the previous round's
fixes, at about $50 a round. Nothing told the operator when to stop.

**Fix.**
- **Round cap.** `kalfa followup` computes the round as the parent's round plus 1, from
  the ledger. It refuses past `policy.max_followup_rounds`, a new optional config field
  with default 3. When it refuses, it prints the remaining open findings as residual risk
  instead.
- **Reopened findings.** A new finding whose file matches a ledger entry marked
  `rejected`, with its line within 15 of it or with the finding text citing that entry's
  ADR number, is tagged `reopens: <id>`. Reopened findings go into a separate final task,
  "Challenges to earlier decisions", which must re-examine each one and either reverse the
  decision with a superseding ADR or keep it.
- **Trend line.** The summary prints the trend across rounds: open findings per round and
  cost per round. Example: `round 1: 45 findings $51 · round 2: 22 findings $47`.

## W6. Budgets stop at one run

`max_run_cost_usd` caps a single run. A chain of follow-up runs has no cap: tohum spent
about $100 over three runs.

**Fix.** Add optional `policy.max_chain_cost_usd`.

- A run's chain is the run itself plus its ancestors, found by following `parentRunId`.
  `parentRunId` is copied from the plan into the run state when the run starts.
- Before each attempt and each review, where `max_run_cost_usd` is already checked, the
  runner also checks this run's spend plus the recorded spend of every ancestor whose
  state is still readable. A missing ancestor counts as 0 and gives one warning.
- Hitting the cap stops the run exactly as the run cap does. The message names it as the
  chain cap.
- `kalfa status` shows the chain total when the run has a parent.

## W7. `--new` prints a misleading note

When the plan has changed, `kalfa run --new` still says the previous run "already
completed N task(s). This is a fresh run and will redo them."

**Fix.**
- Compare the previous run's task ids with the current plan.
- Say "will redo them" only for task ids that appear in both. Otherwise say it is a new
  plan with no overlapping tasks, and name the previous run.
- When the current plan's `parentRunId` equals the previous run, say this is a follow-up
  of that run.

## Docs

`README.md` and the operator skill text in `src/config/templates.ts` must describe:

- `kalfa stop`,
- `status` liveness,
- `kalfa followup` and the ledger,
- `max_followup_rounds`,
- `max_chain_cost_usd`.

Keep them accurate to the code.

## Non-goals

- No change to how builders or reviewers are invoked, to provider support, or to pricing.
- No automatic launching of follow-up runs. `followup` writes files, and a human or
  operator starts the run.
- No semantic or LLM-based deduplication of findings. Matching is mechanical (file, line,
  ADR number).
- No change to `blocking_severity` semantics, gates, lanes scheduling, or worktree
  isolation beyond what W2 and W3 state.
- No UI or TUI work, no new runtime dependencies, and no `schemaVersion` bump without a
  tested migration.
- Do not touch `bench/`.
