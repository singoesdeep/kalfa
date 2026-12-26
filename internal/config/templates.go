package config

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// Starter files written by `kalfa init` (templates.ts). The text is
// byte-identical to the TypeScript's; testdata/parity/init holds the goldens
// and parity_test.go compares them. A backtick cannot appear in a Go raw
// string, so each one is spliced in as "`".

// configHeader is CONFIG_HEADER.
const configHeader = `# kalfa.yaml — the operating envelope for an unattended run.
#
# The single most important property of this file: builder and reviewer should
# be DIFFERENT vendors. A model reviewing its own output shares whatever
# misunderstanding produced the bug.

agents:
  builder:
    provider: claude
    model: sonnet             # alias or full model id; omit for the CLI default
    # bypassPermissions, not acceptEdits: acceptEdits auto-approves edits but
    # NOT Bash, so an unattended builder stops and asks before it can run your
    # tests — and reports success while leaving the work unverified.
    # policy.deny_commands below still holds under bypassPermissions.
    permission_mode: bypassPermissions
    max_turns: 60
    timeout_ms: 1800000       # 30 min per attempt
`

// codexReviewer is CODEX_REVIEWER.
const codexReviewer = `
  reviewer:
    provider: codex
    sandbox: read-only        # the reviewer reads the diff; it must not edit
    timeout_ms: 900000
    # codex reports tokens, not dollars: its cost is ESTIMATED from the
    # ` + "`" + `pricing` + "`" + ` table below and shown as ~$x.
    #
    # If you use claude as the reviewer instead, Kalfa makes it read-only by
    # default (see ` + "`" + `kalfa init` + "`" + ` without codex on PATH for that config).
`

// claudeReviewer is CLAUDE_REVIEWER: the reviewer `kalfa init` writes when
// codex is not installed. Same vendor as the builder, so it is told to be a
// different, stronger model, and it is read-only mechanically rather than by
// request. The tool lists are spelled out even though they are also the
// defaults, so that the config says what it does.
const claudeReviewer = `
  # No codex CLI was found when this file was written, so the reviewer is
  # claude too. That is a real review, but a weaker one: a model from the same
  # vendor tends to share the builder's blind spots. A different, stronger
  # model helps (sonnet builds, opus reviews). A reviewer from a DIFFERENT
  # vendor is better still — install codex and switch to:
  #   reviewer: { provider: codex, sandbox: read-only, timeout_ms: 900000 }
  reviewer:
    provider: claude
    model: opus
    # dontAsk: anything not allowed below is denied rather than prompted for.
    permission_mode: dontAsk
    max_turns: 40
    timeout_ms: 900000
    # Read-only, mechanically. A reviewer that can edit becomes a second
    # builder and quietly "fixes" what it should be reporting. ` + "`" + `tools` + "`" + ` is the
    # whole built-in tool set it is offered; no MCP servers are loaded.
    tools: [Read, Grep, Glob, Bash]
    strict_mcp_config: true
    allowed_tools:
      - Read
      - Grep
      - Glob
      - "Bash(git diff:*)"
      - "Bash(git log:*)"
      - "Bash(git show:*)"
      - "Bash(git status:*)"
    disallowed_tools: [Edit, Write, MultiEdit, NotebookEdit]
`

// configRest is CONFIG_REST. It is in parts so that StarterConfigWith can
// replace the gate list.
const configRest = gatesIntro + "gates:\n" + starterGates + configTail

const gatesIntro = `
# Gates are what replaces your approval. They must be deterministic and
# non-interactive — anything that opens a pager or reads stdin will hang.
# Order matters: the first required failure stops the rest, so put the fastest
# and most fundamental check first.
`

// starterGates is the starter's gate list.
const starterGates = `  - name: typecheck
    run: npm run typecheck
  - name: test
    run: npm test
  # - name: lint
  #   run: npm run lint
  #   required: false         # reported and fed back, but does not force a retry
  #   heavy: false            # a light check: takes no gate slot (policy.gate_slots)
`

// configTail is everything after the gate list.
const configTail = `
policy:
  max_attempts: 3             # attempts per task, including the first
  review: true
  blocking_severity: major    # blocker | major | minor

  # On the final attempt a blocking finding does not cost a retry, it costs
  # the work — everything gets stashed. Reviewers are not oracles (one was
  # observed inventing a blocker, then withdrawing it when asked again with
  # nothing changed), so re-ask once before throwing the work away.
  review_second_opinion: true

  # Check a finding against git before it is allowed to block. A reviewer that
  # reports "you weakened src/x.test.ts" when that file is not in the diff has
  # been refuted by the one authority that cannot be argued with, so the
  # finding is reported and discarded instead of costing the task an attempt.
  # Findings about anything else — missing changes, behaviour — are untouched.
  verify_review_claims: true

  # Files a task should not normally be rewriting. Touching one is not
  # forbidden — it is reported: the reviewer is told to verify the
  # justification rather than accept it, and TASKS.md grows a section naming
  # the change so you see it in the morning. Set to [] to disable.
  protected_paths:
    - "**/*.test.*"
    - "**/*.spec.*"
    - "**/test/**"
    - "**/tests/**"
    - "**/__tests__/**"
    - "**/check.*"
  commit_per_task: true       # one commit per task, so failure never loses work
  branch: kalfa/{run_id}
  use_current_branch: false
  stash_failed_work: true     # park abandoned work; recover with ` + "`" + `git stash list` + "`" + `
  abort_after_consecutive_blocks: 3
  # Maximum minutes to wait for a transient provider failure. 0 stops immediately.
  provider_wait_minutes: 180
  # Independent tasks at once (tasks whose dependencies are all done). 1 runs
  # the plan one task at a time. 2–3 is a good start: each running task gets its
  # own worktree, runs isolation.setup in it (an ` + "`" + `npm ci` + "`" + ` per task), and lands
  # on the run branch rebased onto whatever landed meanwhile — a conflict, or
  # gates that fail on the combination, costs that task an attempt. Needs
  # isolation.mode: worktree. ` + "`" + `kalfa validate` + "`" + ` shows how much your plan allows.
  # parallel: 2
  # With parallel above 1, a heavy gate (every gate unless it says heavy: false)
  # runs only while its lane holds one of gate_slots slots; other lanes wait,
  # and the wait does not count against the gate's timeout. Gates and agents
  # also get KALFA_LANES and, unless already set, GOMAXPROCS, GOFLAGS=-p and
  # VITEST_MAX_WORKERS of logical CPUs / parallel.
  # gate_slots: 1
  # A new lane, and a heavy gate, also waits while free memory is below
  # min_free_memory_mb (default: 25% of RAM) or the CPU is busier than
  # max_cpu_busy (default 0.9). The first lane always starts.
  # min_free_memory_mb: 4096
  # max_cpu_busy: 0.9
  # At any parallel, a heavy gate also takes one of machine_gate_slots slots
  # shared by every Kalfa process of yours on this machine (file locks in your
  # user cache directory), so runs in two repositories never run their full
  # test suites at once. The wait names who holds the slot. 0 turns it off.
  # machine_gate_slots: 1
  # Cost ceilings, checked before every attempt and every review. Each claude
  # call also gets --max-budget-usd set to what is left, so one runaway call
  # stops itself; a codex call is killed once its ESTIMATED cost passes it.
  # max_run_cost_usd: 25.0    # the whole run; hitting it stops the run
  # max_task_cost_usd: 5.0    # one task, all attempts; hitting it blocks that task

  # Shell commands the claude builder is mechanically denied — passed to it as
  # permission deny rules, which hold even under bypassPermissions. These are
  # the actions git cannot undo for you, or that leave the machine. [] disables.
  # (A codex builder has no equivalent; its workspace-write sandbox has no
  # network access by default, which is what stops a push there.)
  deny_commands:
    - "Bash(git push)"
    - "Bash(git push:*)"
    - "Bash(git reset --hard:*)"
    - "Bash(git clean:*)"
    - "Bash(git rebase:*)"
    - "Bash(git filter-branch:*)"
    - "Bash(git stash drop:*)"
    - "Bash(git stash clear:*)"
    - "Bash(npm publish:*)"
    - "Bash(pnpm publish:*)"
    - "Bash(yarn publish:*)"
    - "Bash(rm -rf:*)"
    # The same again for PowerShell, which claude offers beside Bash on Windows.
    - "PowerShell(git push)"
    - "PowerShell(git push:*)"
    - "PowerShell(git reset --hard:*)"
    - "PowerShell(git clean:*)"
    - "PowerShell(git rebase:*)"
    - "PowerShell(git filter-branch:*)"
    - "PowerShell(git stash drop:*)"
    - "PowerShell(git stash clear:*)"
    - "PowerShell(npm publish:*)"
    - "PowerShell(pnpm publish:*)"
    - "PowerShell(yarn publish:*)"

# What the run writes down about itself. Every attempt gets a directory under
# .kalfa/runs/<run-id>/artifacts/<task>/<attempt>/ holding the builder's
# transcript, each gate's stdout and stderr, the diff the reviewer saw, its
# complete findings, and the decision that followed. That is what makes a
# blocking finding checkable in the morning instead of merely reported.
observability:
  artifacts: true
  # Prompts embed task details and whatever the planner learned about your
  # repository, and artifacts are made to be pasted into issues. Opt in.
  capture_prompts: false
  # Values of secret-looking environment variables and the well-known
  # credential shapes are masked already; add your own patterns here.
  redact_patterns: []
  #  - "acme_[A-Za-z0-9]{20,}"

# How you find out the run needs you. Kalfa owns no integrations — it runs one
# command and hands it the run summary as JSON on stdin, with KALFA_* in the
# environment for the one-liner case.
notify:
  # command: 'notify-send "kalfa: $KALFA_EVENT" "$KALFA_DONE done, $KALFA_BLOCKED blocked"'
  # command: 'curl -sS -X POST -H "content-type: application/json" -d @- "$SLACK_WEBHOOK"'
  on: [completed, blocked, failed]
  timeout_ms: 30000

# Where the run works. By default each run gets its own git worktree on its own
# branch, OUTSIDE this repository, and the builder is pointed at that copy —
# your checkout is never switched or edited, and you can keep working in it.
# Uncommitted changes in your checkout are not part of the run: it starts from
# your last commit. Run state stays here, in .kalfa/, so ` + "`" + `kalfa status` + "`" + ` works
# from this checkout.
isolation:
  mode: worktree              # worktree | none (none = work in this checkout)
  dir: null                   # default: ../.kalfa-worktrees/<repo-name>/<run-id>
  # A worktree is a bare checkout: no node_modules, nothing git ignores. These
  # run once in a fresh worktree before the first task; a failure stops the
  # run before any agent is spent.
  setup: []
  keep: true                  # keep the worktree after the run (the branch is always kept)

# Prices for agents that report tokens instead of dollars (codex). Kalfa
# multiplies token counts by these to ESTIMATE cost — shown as ~$x, never as a
# bill. Keyed by model id; the provider name ("codex") prices the CLI's default
# model when no model is set. Built-in estimates cover the common codex models
# and will drift: set your own rates here. A model with no price is reported
# as unknown (a $x+ floor), never guessed.
pricing: {}
#  codex:
#    input_per_mtok: 1.25
#    cached_input_per_mtok: 0.125
#    output_per_mtok: 10
`

// ExampleConfigFor is exampleConfig: the starter kalfa.yaml, with a codex
// reviewer or, without codex, a claude one.
func ExampleConfigFor(codexAvailable bool) string {
	return starterAgents(codexAvailable) + configRest
}

// starterAgents is the starter config up to the end of its agents.
func starterAgents(codexAvailable bool) string {
	if codexAvailable {
		return configHeader + codexReviewer
	}
	return configHeader + claudeReviewer
}

// ExampleConfig is EXAMPLE_CONFIG: the codex-reviewer starter config.
const ExampleConfig = configHeader + codexReviewer + configRest

// SetupPlaceholder is SETUP_PLACEHOLDER: the exact line `kalfa init`
// replaces with the install command it detects.
const SetupPlaceholder = "  setup: []\n"

// ExamplePlan is EXAMPLE_PLAN.
const ExamplePlan = `{
  "version": 1,
  "goal": "Replace this with the one-sentence outcome of the whole run.",
  "tasks": [
    {
      "id": "T1",
      "title": "A small, self-contained first task",
      "details": "Everything the worker needs, written as if it has never seen this plan and cannot ask you anything. Name the files, the conventions, and the edge cases you care about. Vagueness here becomes an assumption recorded as an ADR.",
      "deps": [],
      "files": ["src/example.ts"],
      "acceptance": [
        "State each condition so a reviewer can check it against the diff",
        "Prefer conditions a test can assert over conditions a human must judge"
      ]
    },
    {
      "id": "T2",
      "title": "A task that builds on the first",
      "details": "Tasks run in dependency order, one at a time, each on top of the previous commit.",
      "deps": ["T1"],
      "acceptance": ["..."]
    }
  ]
}
`

// AgentSkill is AGENT_SKILL: the skill that lets a coding agent drive kalfa.
// It is written into the project, not installed globally, because it is only
// correct where a kalfa.yaml is.
const AgentSkill = `---
name: kalfa
description: Run an unattended, gate-driven build with the ` + "`" + `kalfa` + "`" + ` CLI — one agent writes, a second model (ideally another vendor's) reviews, machines approve. Use when the user wants a feature or fix built end-to-end without sitting at the keyboard, when they say "kalfa", "unattended", or "run it overnight", or when a goal is large enough to want a spec, a plan, per-task commits and decision records instead of a single interactive edit session.
---

# Kalfa — driving the unattended build runner

You are the operator, not the builder. Kalfa spawns its own builder (` + "`" + `claude -p` + "`" + `)
and reviewer (` + "`" + `codex` + "`" + `, or ` + "`" + `claude` + "`" + ` when codex is not installed) for every task. Your job is to turn the user's prompt
into a spec and a plan they approve, launch the run, and report what came back.

**Do not write the feature yourself while this skill is active.** If the user
wanted you to write it, they would not have asked for kalfa.

## Preconditions — check before anything else

` + "`" + `` + "`" + `` + "`" + `
kalfa doctor
` + "`" + `` + "`" + `` + "`" + `

It runs nothing of yours, sends no prompts, spends nothing, and exits non-zero
if this repo or machine is not ready. Do not work around a failure it reports —
fix the cause it names, or tell the user. The usual ones:

- **` + "`" + `kalfa` + "`" + ` not on PATH** — install it with
  ` + "`" + `go install github.com/singoesdeep/kalfa/cmd/kalfa@latest` + "`" + ` (or a binary from
  the GitHub releases page) and put its directory on PATH.
- **dirty tree** — by default the run works in its own git worktree, started
  from the last commit, so uncommitted edits are simply *not part of the run*.
  Anything the agents must see — ` + "`" + `docs/SPEC.md` + "`" + `, ` + "`" + `docs/PRD.md` + "`" + `,
  ` + "`" + `kalfa.plan.json` + "`" + ` you just generated — has to be committed first; tell the
  user you did. (With ` + "`" + `isolation.mode: none` + "`" + ` kalfa refuses a dirty tree.)
- **no commits** — the repository needs an initial commit.
- **missing ` + "`" + `claude` + "`" + `, or ` + "`" + `codex` + "`" + ` when the config uses it** — each CLI the
  config names must be installed and logged in. Kalfa shells out to them; there
  is no SDK fallback. codex is optional: without it, ` + "`" + `kalfa init` + "`" + ` configures a
  read-only claude reviewer on a stronger model.

If you are running inside a sandboxed agent, kalfa needs to spawn those CLIs
and reach the network. If ` + "`" + `doctor` + "`" + ` passes but the builder fails immediately,
that is the sandbox — say so and let the user widen it. Do not try to defeat it.

## You replace the interview — never trigger it

` + "`" + `kalfa spec` + "`" + ` and ` + "`" + `kalfa plan` + "`" + ` stop and ask the user questions on stdin. You
cannot answer those and neither can a piped shell, so **always pass
` + "`" + `--no-interview` + "`" + `**. Do the interview yourself instead, in chat, where you can
also read the repository:

1. Read enough of the codebase to know what the goal touches.
2. Ask the user *every* open question in one message — the same batching kalfa
   would do. Give each one a suggested answer they can simply accept.
3. Fold the answers into a detailed goal of a sentence or two. That is the only
   input the planner gets, and a vague goal becomes an assumption nobody will
   be awake to catch.

## The sequence

` + "`" + `` + "`" + `` + "`" + `bash
kalfa doctor                              # ready?
kalfa spec "<goal, with the answers folded in>" --no-interview
#   -> writes docs/PRD.md and docs/SPEC.md
kalfa plan --no-interview                 # reads SPEC.md, writes kalfa.plan.json
kalfa validate                            # config + plan + execution order
kalfa run                                 # the long one — see below
` + "`" + `` + "`" + `` + "`" + `

**Stop and show the user the spec and the plan before running.** Two things
matter, and both are cheap to fix now and expensive to fix at 3am:

- **The Non-goals section of ` + "`" + `docs/SPEC.md` + "`" + `.** It is the only thing the
  reviewer can hold a diff against. If it is thin, the run builds things nobody
  asked for.
- **Each task's ` + "`" + `details` + "`" + ` in ` + "`" + `kalfa.plan.json` + "`" + `.** Every vague field becomes an
  assumption recorded as an ADR. Read them back to the user.

Edit those files directly if the user wants changes, then re-run
` + "`" + `kalfa validate` + "`" + `. Regenerate with ` + "`" + `--force` + "`" + ` if the change is large.

Do not launch ` + "`" + `kalfa run` + "`" + ` without explicit approval. It spends real money on
the builder's and the reviewer's models and it writes commits.

## Launching the run

A run takes hours and will outlive your command timeout, so **launch it
detached and poll**. Do not block on it.

` + "`" + `` + "`" + `` + "`" + `bash
mkdir -p .kalfa && nohup kalfa run > .kalfa/run.log 2>&1 &
` + "`" + `` + "`" + `` + "`" + `

` + "`" + `` + "`" + `` + "`" + `powershell
New-Item -ItemType Directory -Force .kalfa | Out-Null
Start-Process kalfa -ArgumentList 'run' -NoNewWindow ` + "`" + `
  -RedirectStandardOutput .kalfa\run.log -RedirectStandardError .kalfa\run.err
` + "`" + `` + "`" + `` + "`" + `

` + "`" + `.kalfa/` + "`" + ` is Kalfa's own state directory and it ignores itself from within, so
these logs are invisible to git and never count against the clean-tree check.

Then follow it with commands that cost nothing and make no API calls:

` + "`" + `` + "`" + `` + "`" + `bash
kalfa status --watch    # follow until it ends, then exit
kalfa status            # the board, once
kalfa status --json     # the raw record
` + "`" + `` + "`" + `` + "`" + `

` + "`" + `--watch` + "`" + ` is the one to use: it prints each transition as it happens and exits
when the run reaches a terminal state, so you do not have to guess a polling
interval. Its exit code tells you what happened without parsing anything:

| Code | Meaning |
|---|---|
| ` + "`" + `0` + "`" + ` | finished, every task done |
| ` + "`" + `2` + "`" + ` | finished, but something is blocked or skipped — read ` + "`" + `BLOCKED.md` + "`" + ` |
| ` + "`" + `3` + "`" + ` | the run stopped without finishing (killed, crashed, rebooted) — resume it |
| ` + "`" + `1` + "`" + ` | there was nothing to watch |

If the user wants to be told rather than to watch, set ` + "`" + `notify.command` + "`" + ` in
` + "`" + `kalfa.yaml` + "`" + `. It runs one shell command at the end with the run summary as JSON
on stdin and ` + "`" + `KALFA_EVENT` + "`" + `/` + "`" + `KALFA_BLOCKED` + "`" + `/` + "`" + `KALFA_RUN_DIR` + "`" + ` in the environment.

Kalfa holds one lock per working tree. Never start a second run beside a live
one, and do not reach for ` + "`" + `--force` + "`" + ` to take the lock unless the user confirms
the other run is genuinely dead.

` + "`" + `kalfa status` + "`" + ` tells you which it is. An unfinished run is **in progress** only
while the lock in ` + "`" + `.kalfa/run.lock` + "`" + ` names that run and its pid is alive.
Otherwise it says **interrupted**, lists the tasks it left running as
interrupted, and prints the resume command. ` + "`" + `kalfa status --json` + "`" + ` carries the
same answer as ` + "`" + `"live": true|false` + "`" + `.

### Stopping a run

Only when the user asks for it:

` + "`" + `` + "`" + `` + "`" + `bash
kalfa stop
` + "`" + `` + "`" + `` + "`" + `

It reads the lock. If the pid is alive, it ends that process and all its
descendants (` + "`" + `taskkill /PID <pid> /T /F` + "`" + ` on Windows; elsewhere SIGTERM to each
descendant and the runner, then SIGKILL after 5 seconds). It journals
` + "`" + `run_stopped` + "`" + ` and removes the lock once the pid is confirmed dead. It never
marks the run finished, so ` + "`" + `kalfa run --run-id <id>` + "`" + ` resumes it. It prints the
run it stopped, the tasks it interrupted and that resume command. With no lock,
or a dead pid, it kills nothing and exits 0. Exit 1 means something survived:
report what it printed and do not kill processes by hand.

Exit codes for ` + "`" + `kalfa run` + "`" + `: ` + "`" + `0` + "`" + ` finished clean, ` + "`" + `2` + "`" + ` finished with blocked or
skipped tasks, ` + "`" + `1` + "`" + ` something failed before the run started.

### Watching in more detail

- ` + "`" + `kalfa run --verbose` + "`" + ` prints every command, the builder's tool calls, and the
  gates' output as it arrives. Use it when a run is behaving strangely.
- ` + "`" + `kalfa run --jsonl` + "`" + ` puts the structured event stream on stdout instead of
  prose, for a TUI or a CI log viewer. The human summary moves to stderr.
- ` + "`" + `kalfa status --watch --json` + "`" + ` gives the same events for a run you did not
  launch yourself.

### The panel is for the user, not for you

` + "`" + `kalfa panel` + "`" + ` serves a local web page on 127.0.0.1 where the user can watch a
run, read its history and start commands. It exists for the human. Keep using
the CLI yourself — ` + "`" + `kalfa status --watch` + "`" + `, ` + "`" + `kalfa status --json` + "`" + ` and the
files below — and do not start the panel for your own use or drive it over
HTTP. If the user wants to follow along in a browser, tell them to run
` + "`" + `kalfa panel` + "`" + ` themselves and open the URL it prints; closing it does not
stop the run.

## Reporting back

The run worked in its own worktree, not in this checkout. ` + "`" + `kalfa status` + "`" + `
prints its path and branch; ` + "`" + `TASKS.md` + "`" + `, ` + "`" + `BLOCKED.md` + "`" + ` and ` + "`" + `docs/adr/` + "`" + ` below
are in that worktree (or on the branch: ` + "`" + `git show kalfa/<id>:TASKS.md` + "`" + `).

When it ends, read these and summarise. Do not paste them.

| File | What you are looking for |
|---|---|
| ` + "`" + `TASKS.md` + "`" + ` | the board — read its "Tests and checks were modified" section first |
| ` + "`" + `BLOCKED.md` + "`" + ` | what it would not do, the reviewer's finding, the stash to recover from |
| ` + "`" + `docs/adr/README.md` + "`" + ` | every decision it made instead of asking |
| ` + "`" + `git log --oneline` + "`" + ` | one commit per task, on the run's branch |

Every summary above is short on purpose, and each one names the file holding
the long version. Those live under ` + "`" + `.kalfa/runs/<run-id>/artifacts/<task>/<attempt>/` + "`" + `:

| File | What it holds |
|---|---|
| ` + "`" + `builder.stdout.log` + "`" + `, ` + "`" + `builder.tools.jsonl` + "`" + ` | what the worker's CLI printed, and every tool call it made |
| ` + "`" + `gates/<name>.stdout.log` + "`" + `, ` + "`" + `.stderr.log` + "`" + ` | each gate's full output, untrimmed |
| ` + "`" + `diff.patch` + "`" + `, ` + "`" + `diff.stat.txt` + "`" + ` | the diff the reviewer was actually shown |
| ` + "`" + `review.findings.json` + "`" + `, ` + "`" + `review.raw.txt` + "`" + ` | its complete findings, and its untruncated response |
| ` + "`" + `decision.json` + "`" + ` | what the attempt concluded, why, and which files prove it |

` + "`" + `.kalfa/journal.jsonl` + "`" + ` is the append-only event stream behind all of it.

Lead with what needs the user:

1. **Blocked tasks.** State the reviewer's specific claim and whether you
   verified it — open ` + "`" + `review.findings.json` + "`" + ` and ` + "`" + `diff.patch` + "`" + ` for that attempt
   and check the claim against the diff rather than repeating it. A block is
   usually a real finding: the reviewer has caught correctness bugs the gates
   could not see. It is also sometimes a wrong *plan* rather than wrong code,
   and occasionally simply false. Say which you think it is, and why.
2. **Protected-path touches.** Any task that changed tests, specs or checks. A
   convincing rationale for weakening a test is exactly what a bad change looks
   like, so read those diffs and verify the argument rather than weighing it.
3. **Assumptions** the user may disagree with, from the ADRs.
4. Cost, saying what kind of number it is: ` + "`" + `~$x` + "`" + ` is partly an **estimate**
   (codex reports tokens, priced from a table), ` + "`" + `$x+` + "`" + ` is a **floor** (some
   agent reported nothing usable).

## Resuming

An interrupted or partly blocked run resumes, skipping finished tasks:

` + "`" + `` + "`" + `` + "`" + `bash
kalfa run --run-id <id>
` + "`" + `` + "`" + `` + "`" + `

Kalfa refuses a bare ` + "`" + `kalfa run` + "`" + ` while an unfinished run exists, because
starting fresh silently redoes work already paid for. Pass ` + "`" + `--new` + "`" + ` only when
the user says to throw the previous run away.

A resume reuses the run's worktree (or recreates it from the branch if it was
deleted). That worktree may be dirty — the interrupted task's work is in there
on purpose, and its retry prompt tells the worker to go and read it. Do not
clean it up first.

## Following up review findings

Findings below ` + "`" + `blocking_severity` + "`" + ` land without forcing a retry. To carry them
forward, once a run has ended:

` + "`" + `` + "`" + `` + "`" + `bash
kalfa followup --force    # --run-id <id> for a run other than the latest
` + "`" + `` + "`" + `` + "`" + `

It calls no agents and spends nothing. It writes three files:

- **` + "`" + `kalfa.findings.json` + "`" + `**, the committed ledger. Each finding from a task's
  last reviewed attempt is added once, by its stable id ` + "`" + `<runId>:<task>:<n>` + "`" + `,
  with ` + "`" + `status: "open"` + "`" + `. Re-running is idempotent.
- **` + "`" + `docs/review/findings-<runId>.md` + "`" + `**, the open findings to show the user.
- **` + "`" + `kalfa.plan.json` + "`" + `**, with ` + "`" + `parentRunId` + "`" + ` set. It has one task per source
  area (the first two path segments), and tasks that share a file are chained
  through ` + "`" + `deps` + "`" + `. Builders verify each finding, then either fix it with a
  regression test or reject it with an ADR, and set its ledger status to
  ` + "`" + `fixed` + "`" + ` (with ` + "`" + `test` + "`" + `) or ` + "`" + `rejected` + "`" + ` (with ` + "`" + `adr` + "`" + `).

Without ` + "`" + `--force` + "`" + ` it refuses, writing nothing, whenever ` + "`" + `kalfa.plan.json` + "`" + `
exists, which after a run it almost always does. ` + "`" + `--force` + "`" + ` overwrites it, so
tell the user before you replace a plan they have not seen.

Then show the user the findings list and the new plan, and treat it like any
other plan: ` + "`" + `kalfa validate` + "`" + `, commit the three files, and launch only with
approval. Kalfa never starts a follow-up run on its own. The run starts from
the last commit, so if the findings are about code still only on
` + "`" + `kalfa/<id>` + "`" + `, that branch has to be merged first. Ask the user.

**Rounds.** The summary prints a trend, e.g. ` + "`" + `round 1: 45 findings $51.00 ·
round 2: 22 findings $47.00` + "`" + `. Report it: it is how the user decides whether
another round is worth it. Past ` + "`" + `policy.max_followup_rounds` + "`" + ` (default 3),
` + "`" + `followup` + "`" + ` refuses, writes nothing, exits 1, and prints the open findings as
residual risk. ` + "`" + `--force` + "`" + ` does not lift that. Report the residual risk, and do
not raise the cap without the user. A new finding that lands on a ` + "`" + `rejected` + "`" + `
ledger entry (same file, and within 15 lines or citing its ADR) is tagged
` + "`" + `reopens` + "`" + `. It goes into a final "Challenges to earlier decisions" task. Point
those out: they question a decision the user may have accepted.

## Configuration worth checking

In ` + "`" + `kalfa.yaml` + "`" + `, before the first run in a repository:

- **builder and reviewer should be different vendors.** ` + "`" + `validate` + "`" + ` warns when
  they are not. A claude reviewer works and is read-only by default, but is a
  weaker review — at least make it a different, stronger model than the builder.
- **gates** — a typecheck and tests at minimum. With no gates, nothing verifies
  the work but the reviewer.
- **builder ` + "`" + `permission_mode` + "`" + `** — ` + "`" + `acceptEdits` + "`" + ` auto-approves edits but *not*
  Bash, so unattended it stops and asks before it can run your tests, and
  reports that as a finished task. Use ` + "`" + `bypassPermissions` + "`" + `, or list ` + "`" + `Bash` + "`" + ` in
  ` + "`" + `allowed_tools` + "`" + `.
- **` + "`" + `policy.protected_paths` + "`" + `** — leave it on. It is the mechanical half of the
  test-tampering check, and the reviewer alone is not enough.
- **` + "`" + `policy.max_run_cost_usd` + "`" + `, ` + "`" + `policy.max_chain_cost_usd` + "`" + `** — the first
  caps one run. The second caps a chain of follow-up runs: the run plus every
  ancestor reached through ` + "`" + `parentRunId` + "`" + `, with an ancestor whose state cannot
  be read counted as $0 and one warning. Either one stops the run when it is
  reached. ` + "`" + `kalfa status` + "`" + ` shows the chain total for a follow-up run.
- **` + "`" + `isolation.setup` + "`" + `** — the worktree is a bare checkout with no installed
  dependencies. If the project has a lockfile, setup must install from it
  (` + "`" + `npm ci` + "`" + `, ` + "`" + `pnpm install --frozen-lockfile` + "`" + `, ...), or every gate fails.
  ` + "`" + `kalfa doctor` + "`" + ` warns when it is missing.

` + "`" + `kalfa contract` + "`" + ` prints the autonomy contract every agent is handed, if you
need to explain to the user why kalfa did something instead of asking.
`

// parallelPlaceholder is the line StarterConfigWith replaces with
// policy.parallel.
const parallelPlaceholder = "  # parallel: 2\n"

// StarterConfigWith is ExampleConfigFor with its gates, policy.parallel and
// isolation.setup replaced. gates is the YAML text of the list's items,
// indented by two spaces; without an item the list is empty and the comments
// in the text are kept. An empty setup leaves the starter's.
func StarterConfigWith(codexAvailable bool, gates string, parallel int, setup []string) string {
	key := "gates:\n"
	if !hasYAMLContent(gates) {
		key = "gates: []\n"
	}
	if gates != "" && !strings.HasSuffix(gates, "\n") {
		gates += "\n"
	}
	// Only the tail is searched: a gate's text may hold the same lines.
	tail := strings.Replace(configTail, parallelPlaceholder, "  parallel: "+strconv.Itoa(parallel)+"\n", 1)
	if len(setup) > 0 {
		quoted := make([]string, len(setup))
		for i, command := range setup {
			quoted[i] = YAMLString(command)
		}
		tail = strings.Replace(tail, SetupPlaceholder, "  setup: ["+strings.Join(quoted, ", ")+"]\n", 1)
	}
	return starterAgents(codexAvailable) + gatesIntro + key + gates + tail
}

// hasYAMLContent is whether text has a line that is not blank or a comment.
func hasYAMLContent(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			return true
		}
	}
	return false
}

// YAMLString is s as a double-quoted YAML string: jsstr.Encode's, with the
// characters JSON allows raw but YAML refuses or reads as a line break
// escaped too.
func YAMLString(s string) string {
	var b strings.Builder
	for _, r := range jsstr.Encode(s) {
		if YAMLUnsafe(r) {
			fmt.Fprintf(&b, `\u%04x`, r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// YAMLUnsafe is whether r cannot stand as itself on a line of YAML: it is a
// control character, ends the line, or is not allowed in a document.
func YAMLUnsafe(r rune) bool {
	switch r {
	case '\u2028', '\u2029', '\ufeff', '\ufffe', '\uffff':
		return true
	}
	return unicode.IsControl(r)
}
