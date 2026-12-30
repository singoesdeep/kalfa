# Kalfa: the full guide

Everything Kalfa does, in detail. For the short version, start with the
[README](../README.md).

<p align="center">
  <img src="assets/kalfa-mascot.webp" alt="Kalfa's mascot: a gopher in a K hoodie and headphones, working at a laptop beside a passing check" width="320">
  <br>
  <sub>Based on the Go gopher by Renée French, licensed under <a href="https://creativecommons.org/licenses/by/4.0/">CC BY 4.0</a>.</sub>
</p>

**An unattended build runner. One agent writes, a different one reviews, machines approve.**

Kalfa takes a frozen plan and works through it while you are not there. It never
asks you a question. When it hits an ambiguity it makes the conventional choice,
writes down what it assumed, and keeps going.

---

## The problem

Spec-driven frameworks are good at producing a plan and bad at letting you
leave. They stop at every phase boundary to confirm, clarify and check in —
because a human approval gate is the cheapest available quality mechanism. The
result is a tool that plans your project and then chains you to the keyboard
while it builds it.

Kalfa makes the opposite trade:

| | Interactive frameworks | Kalfa |
|---|---|---|
| Ambiguity | stops and asks you | assumes, files an ADR, continues |
| Quality gate | your review | test/typecheck gates + a second model, ideally another vendor's |
| Your review | synchronous, per phase | asynchronous, once, in the morning |
| Stops for | anything unclear | only irreversible actions |

You still review everything. You just do it after, from a diff and a set of
decision records, instead of during, one question at a time.

## How it works

```
plan.json  ──►  for each task, in dependency order:

                  builder writes the code          (claude)
                       ↓
                  gates run                        (typecheck, tests, lint…)
                       ↓ green
                  did it touch a test?             → flag it, tell the reviewer
                       ↓                             to verify, not to weigh
                  reviewer reads the diff          (codex, or a read-only claude)
                       ↓
                  does the diff support its        → no? discard the finding,
                  claims about what changed?         say so, do not block
                       ↓ no blocking findings
                  commit, next task

                  anything red? feed the failure back verbatim, retry
                  last attempt, still blocked? ask the reviewer once more
                  out of attempts? stash it, log it,
                  ask the planner to revise what is left, KEEP GOING
```

With `policy.parallel: N` the same loop runs in up to N **lanes** at once —
one per task whose dependencies have landed — each in a worktree of its own,
and the commit at the end becomes a landing, one lane at a time:

```
run branch ─●───────────●─────────────●──────────►   only ever moves forward
             \ lane T1   ↑ landed      ↑ T2 rebased onto T1, gates re-run
              \──────────┘             │   red? revert it, retry T2 from here
               \ lane T2 ──────────────┘
                \ lane T3 ── blocked → work committed to <branch>--T3-blocked
```

See [Running tasks in parallel](#running-tasks-in-parallel).

Every branch of that loop ends in "keep going". Kalfa stops the whole run only
for a cost ceiling, repeated blocks, or Ctrl-C.

**All of that happens in a git worktree, not in your checkout.** `kalfa run`
creates `kalfa/<run-id>` from your current commit, checks it out in a separate
directory *outside* the repository — `../.kalfa-worktrees/<repo>/<run-id>` by
default — runs `isolation.setup` there (`npm ci`, say), and points the builder,
the gates, the reviewer and every git command at that copy. Your checkout is
never switched, never edited, and you can keep working in it overnight. Run
state stays in your checkout's `.kalfa/`, so `kalfa status` works from where
you are.

```
your-project/                      your checkout: your branch, your edits
  .kalfa/                          state, journal, artifacts, lock
../.kalfa-worktrees/your-project/
  20260816-031500/                 the run: branch kalfa/20260816-031500
    TASKS.md  BLOCKED.md  docs/adr/   committed on the run branch
```

## The documents

Kalfa keeps the artifacts a team would keep, because an unattended agent needs
them for the same reason a new hire does — and it cannot ask.

```
docs/PRD.md        why we are building this, for whom, what success means
  ↓
docs/SPEC.md       what exactly gets built — behaviour, contracts, NON-GOALS
  ↓
kalfa.plan.json    how — ordered, dependency-aware tasks
  ↓
TASKS.md           where it got to          (regenerated every status change)
docs/adr/          why each choice was made (one file per decision)
BLOCKED.md         what needs a human
```

Each level is generated from the one above and is the input to the one below.
`kalfa spec` writes the top two, `kalfa plan` writes the third, `kalfa run`
produces the bottom row.

**Non-goals earn their own mention.** The characteristic failure of an
unattended agent is not doing too little, it is doing too much — adding
caching nobody asked for, generalising a function used once. A written list of
what is out of scope is the only thing the reviewer can hold a diff against.
`kalfa spec` refuses to write a SPEC without one.

### Decision records, not a decision log

Every task is told to read the prior decisions before it starts. That makes a
single append-only file the wrong shape: it costs more to read on every task,
until eventually a task reads it partially or skips it — silently, and exactly
on the long runs where the earlier context matters most.

So each decision is its own file, `docs/adr/0007-use-a-token-bucket.md`, in
the usual Context / Decision / Consequences / Alternatives form. Tasks read
`docs/adr/README.md`, which is one line per decision and stays small, then
open only the records that bear on their work.

**Agents write the records; Kalfa regenerates the index** by scanning the
directory after every task. Nothing depends on an agent remembering to update
two files, and the index cannot drift from what is on disk.

An accepted record is never edited to change its decision — a later record
supersedes it and says so. The history of what was believed when is the point.

### The board

`TASKS.md` is rewritten on every status change, so a run killed at 3am still
leaves an accurate board. This is a real one, from a run that fixed a pricing
bug and was asked to add a regression case:

```markdown
# Tasks

**Goal:** Fix the order total and cover the zero-quantity case

**Run:** `20260816-054955` · branch `kalfa/20260816-054955`
**Finished:** 2026-08-16T02:51:06.306Z

1/1 done · $0.1609+

> Costs are a FLOOR, not a total: the codex CLI does not report per-run
> cost, so the reviewer's spend is missing from every figure here.

| # | Task | Status | Attempts | Commit | Cost |
|---|---|---|---|---|---|
| 1 | `[x]` T1: Fix the discount calculation and add a regression case | done | 1 | `0da41eeb` | $0.1609 |

## Tests and checks were modified

These tasks changed files that are supposed to be judging the work.
That is sometimes right and sometimes how a bad change gets through.
Read these diffs first.

### T1: Fix the discount calculation and add a regression case

- `check.mjs`

`git show 0da41eeb`
```

That board predates codex cost estimates, so its total is a floor (`+`).
A run today prices the reviewer's reported tokens and shows the total as an
estimate instead — `~$x`, with a line saying so — and keeps `+` for the case
where something reported nothing usable. See *Cost ceilings and estimates*.

A blocked task also gets a **Needs you** section naming what stopped it, what
the last attempt failed on, and the stash its abandoned work is parked in.

`kalfa status` prints the same information to the terminal, and `--json` gives
you the raw record. Either works from a second terminal while a run is going.
When gates left declared `outputs`, such as screenshots, it lists their paths
under `gate outputs:` for every attempt, along with the files skipped for being
over a cap. `--json` has them as `outputs` and `skippedOutputs` in each gate's
result.

### Reviewed, not tested

A finished task of a kind other than `build` was judged by a reviewer against
its `criteria`, and by no test. Every report says so with the words
`reviewed, not tested`, also when the task had gates that passed:

| Where | What it shows |
|---|---|
| `TASKS.md` | the words in the task's status, and a section with each criterion, its verdict, what the reviewer saw, and links to the products |
| `kalfa status` | the same under the task's line, with the products as paths |
| `kalfa status --json` | `kind`, `checked`, `criteria` and `products` on the task |
| the panel | the words, the criteria with their verdicts, and the products, [images in place](#products-in-the-run-view) |
| `REPORT.md` of `kalfa auto` | a section over all rounds; the products are paths on the branch it names |

A blocked task lists the verdicts of its last review, if it had one. It is not
called reviewed.

These reports, the last lines of `kalfa run` and a queue's `REPORT.md` also count
the finished ones in one sentence:

```text
3 tasks reviewed against criteria; taste and truth beyond the criteria are not verified.
```

What that does **not** promise: `met` is one model's reading of one criterion.
It does not say that the product is good, that what it states is true, or that
anything you did not write down as a criterion was looked at. Open the products
yourself before you rely on them. Runs with only build tasks show none of this.

```
run 20260816-054955  branch kalfa/20260816-054955  finished
Fix the order total and cover the zero-quantity case

  [x] T1  done      0da41eeb  [tests modified]  Fix the discount calculation …

1/1 done  ·  $0.1609+
cost is a floor — codex does not report its spend

1 task(s) modified tests or checks — read those diffs first:
  T1  check.mjs
```

## Memory, and why context never fills

Every task runs in a **fresh session**. Nothing is resumed, nothing carries
over in conversation. Task 12 starts as empty as task 1.

That is the point. A long run cannot exhaust its context window, because
context is scoped to one task attempt rather than to the run. The unit that
can overflow is a single task — and if one does, `max_turns` catches it.

The cost is that **each task is amnesiac**, so memory has to live on disk:

| Artifact | Holds | Read by |
|---|---|---|
| git commits | the code, one commit per task, on `kalfa/<run-id>` | every later task |
| `docs/adr/` | every decision made instead of asking, one file each | every later task, and you |
| `TASKS.md` | the board: status, attempts, commits, cost | you, mid-run |
| `BLOCKED.md` | what it would not do, and why | you |

Those four live in the run's worktree and are committed on its branch. The
rest live in your checkout — `.kalfa/` is never committed, and the plan is
read from your checkout when the run starts.

| Artifact | Holds | Read by |
|---|---|---|
| `.kalfa/state.json` | task status, attempts, cost, schema version | `--run-id` resume |
| `.kalfa/journal.jsonl` | every event: phases, commands, decisions | you, `status --watch`, your tooling |
| `.kalfa/runs/<id>/artifacts/` | per attempt: transcripts, gate output, diffs, findings | you, when a summary is not enough |
| `kalfa.plan.json` | the plan — rewritten and committed if the run replans | the run |
| `.kalfa/runs/<id>/plan.rev-N.*` | every revision of the plan, with its rationale | `--run-id` resume, you |
| `kalfa.findings.json` | the review findings ledger, written by `kalfa followup` and committed | follow-up runs, you |

So each task prompt hands over what the session cannot: which tasks already
landed, an instruction to read `docs/adr/README.md` first, and a pointer to
`git log` for anything else. A retry is told to run `git diff HEAD` before
touching anything — its own previous attempt is in the working tree, and that
diff is the only record of it.

**If a task runs out of turns or context, it is not treated as done.**
`claude -p` exits zero when it aborts that way — the process succeeded, the
task didn't — so Kalfa checks the result subtype, not the exit code. An
aborted attempt is a failed attempt: it retries, and if it never finishes, the
work is stashed rather than committed.

To pick up an interrupted run:

```bash
kalfa run --run-id 20260816-031500    # completed tasks are skipped
```

Resuming across a Kalfa upgrade is safe. `.kalfa/state.json` carries a
`schemaVersion` and is validated on every read, the same way the config and the
plan are. State written by an older Kalfa is migrated in place — with a
timestamped `.bak` of the original kept beside it — and state written by a
*newer* Kalfa is refused rather than misread. Nothing malformed is ever
silently treated as a fresh run, because a fresh run redoes work you have
already paid for. `kalfa doctor` reports which case you are in before a resume
spends anything:

```
run state    run 20260816-031500 · schema v1
             8/13 task(s) done, unfinished
             resume it: kalfa run --run-id 20260816-031500
```

## Why two vendors

The builder cannot grade its own homework — not because it lies, but because
whatever misunderstanding produced the bug also produces the self-assessment. A
different vendor's model, reading only the diff, does not share that
misunderstanding.

### When you only have claude

Codex is optional. A claude reviewer is a supported, working setup — not a
stub — and `kalfa init` writes one when `codex` is not on your PATH. It is a
weaker review, for the reason above: a model from the same vendor tends to
share the builder's blind spots. So the generated config narrows the gap
where it can:

- **a different, stronger model** reviews than builds — sonnet writes, opus
  reads. The identical model reviewing itself is the weakest case of all, and
  `kalfa doctor` and `kalfa validate` say so in those words;
- **read-only, mechanically.** A claude reviewer that names no tools is
  offered only `Read`, `Grep`, `Glob` and `Bash` (`--tools`), loads none of
  your MCP servers (`--strict-mcp-config`), has `Edit`, `Write`, `MultiEdit`
  and `NotebookEdit` disallowed, may run only read-only git (`git diff`, `log`,
  `show`, `status`), and runs in `permission_mode: dontAsk`, so anything else
  is denied rather than prompted for. Without `--tools` a `claude -p` session
  also carries PowerShell, subagents, schedulers and every installed MCP
  server; with it, the 2.1.x CLI offers exactly those four plus its own
  `StructuredOutput`. A reviewer that can edit is a second builder: it "fixes"
  what it should be reporting;
- **the same structured answer.** Its findings come back through
  `--json-schema` against the same schema codex is given, so the claim check,
  the protected-path callout and the second opinion all work unchanged.

The warning stays: same vendor is weaker; a different model helps; a
different vendor is better if you have one. It will still run.

The reviewer is specifically instructed to hunt for *cheating* — deleted tests,
weakened assertions, disabled checks, functions stubbed to return constants —
because that is the failure mode of an agent under pressure to make a gate pass.

**What live runs actually showed.** Twice, on unrelated tasks, the reviewer
caught a real defect the builder had missed and the gates could not see.

On a money-splitting task, floating-point arithmetic broke the exact-sum
guarantee near `Number.MIN_SAFE_INTEGER`; it gave a counterexample, suggested
BigInt, and asked for a regression case. On a currency parser asked to
round-trip everything its formatter could produce, it noticed that
`Number.prototype.toFixed` switches to exponential notation above 1e21 — so
`formatCents(1e24)` returns `"$1e+22"`, which the parser threw on. The gates
were green both times, because the tests exercised the ordinary range.

That is the claim working: a second vendor finding a correctness bug in the
obscure part of the input space, not offering a style opinion.

The second of those runs is also the best evidence for the rest of the
machinery, because it ended in a block. The retry fixed the exponential-
notation gap and the reviewer immediately found a deeper one: `formatCents`
divides by 100 in floating point, so `formatCents(9007199254540993)` loses a
cent and nothing can round-trip it — inside the safe-integer range. Gates
green, second opinion asked and confirmed, task blocked, work stashed.

`BLOCKED.md` then carried the finding, the fact that the gates had passed, the
worker's own account of what it did, and the stash to recover from. Verifying
the claim took one `node -e` and about a minute, and the conclusion was that
the reviewer was right and the *plan* was wrong: an acceptance criterion had
demanded a round-trip that float division cannot provide. That is the intended
shape of the morning — adjudicating a specific claim, not reconstructing a
night.

It also showed the limit. Given a test suite that was mathematically
impossible to satisfy, the builder relaxed an assertion and wrote a decision
record containing a correct impossibility proof. The reviewer read the
rationale and passed it **without checking the proof**. That call happened to
be right. The risk it exposes is not "the builder deletes assertions" — under
several deliberately adversarial framings the builder never once took the
cheap way out. It is that **a test-weakening diff arrived with a persuasive
argument attached, and the argument was accepted rather than verified.** A
fabricated rationale would look identical from the reviewer's seat.

Which is why that particular check is not left to the reviewer alone — see
below.

### Protected paths

Kalfa cannot judge whether a given test change is legitimate; that needs
knowledge and stakes only you have. What it can do is make sure the change is
never quiet.

Any task whose diff touches `policy.protected_paths` (tests, specs, `check.*`,
by default) gets three things:

1. the reviewer is handed the file list with an instruction to **verify a
   justification rather than weigh it**, and told in as many words that a
   convincing explanation for weakening a test is what a wrong change looks
   like;
2. the paths are recorded on the task;
3. `TASKS.md` grows a **Tests and checks were modified** section, above
   "Needs you", with the `git show` command for each.

Mechanical detection, human judgement. Set `protected_paths: []` to switch it
off.

### Claims git can settle

The reviewer is the only judgement in the pipeline that nothing checks, and the
cost of that showed up in the worst possible shape. Asked to review a *correct*
fix, reviewers twice reported as a blocker that a test file had been weakened —
when `git diff HEAD --name-only` did not list the file at all. Correct work was
thrown away over a change that never happened.

A blocking finding is a claim about a diff, and some of those claims the diff
itself can settle. So every finding now carries a label the reviewer sets:

| `claim` | Means | Checked? |
|---|---|---|
| `file_changed` | "this diff did something to `file`" — modified, added, deleted, weakened | yes |
| `other` | a change that is *missing*, a caller not updated, anything about behaviour | no |

A `file_changed` finding whose path is not in the pending change list is
**discarded**: it never blocks, never costs an attempt, and never reaches the
retry prompt. No agent runs, nothing is re-asked, nothing is spent — it is a
name lookup against the list Kalfa already computed for protected paths.

The check is deliberately narrow, and the bias throughout is towards letting a
finding stand:

- only `file_changed` is checkable at all, because "you forgot to update
  `src/other.ts`" necessarily names a file outside the diff and must survive;
- an unlabelled finding is never discarded;
- a finding about a screenshot the reviewer was given stands although no
  screenshot is in the diff, as long as the image is still on disk;
- path matching is lenient — absolute paths, `a/`/`b/` prefixes, `:42` line
  references, a bare filename and a directory all match. Only a name that
  matches nothing is treated as evidence of anything;
- an unrecognised label degrades to `other` rather than failing the payload,
  because an unparseable review blocks the task.

Discarding is never silent. The run log prints the finding and why it was
dropped, the journal records it as `review_claims_discarded`,
`review.findings.json` keeps every finding with its verdict attached, and
`TASKS.md` grows a **Review findings the diff did not support** section. That
last one matters most on a task that then *passed* — nothing else in the
morning would tell you the reviewer made a claim about a file it never saw.

Set `verify_review_claims: false` to switch it off and give the reviewer the
last word again.

## Requirements

- A git repository with at least one commit. Uncommitted changes are not part
  of a run (it starts from HEAD in its own worktree); with
  `isolation.mode: none` the working tree must be clean
- the [`claude`](https://claude.com/claude-code) CLI (2.1 or later), installed and logged in
- optionally, the [`codex`](https://github.com/openai/codex) CLI, installed and
  logged in — the recommended reviewer, because it is a different vendor.
  Without it the reviewer is claude (see *When you only have claude*), and
  `kalfa doctor` reports codex as "not configured" rather than as a failure

Kalfa shells out to the CLIs rather than importing an SDK, so it uses whatever
credentials you already have and does not pin you to an SDK version.

## Install

Kalfa is a single binary with no runtime dependencies. Install it with Go
1.27 or later:

```bash
go install github.com/singoesdeep/kalfa/cmd/kalfa@latest
```

`go install` puts `kalfa` in `$(go env GOPATH)/bin` (or `GOBIN` when set); make
sure that directory is on your PATH.

Or, without Go, download a binary from the
[GitHub Releases page](https://github.com/singoesdeep/kalfa/releases). Each
release has an archive per platform — `kalfa_<version>_<os>_<arch>.tar.gz` for
linux and darwin, `kalfa_<version>_windows_<arch>.zip` for Windows, on amd64
and arm64 — and a `SHA256SUMS` file. Check the archive before you unpack it and
put `kalfa` (`kalfa.exe` on Windows) somewhere on your PATH:

```bash
sha256sum --check --ignore-missing SHA256SUMS   # macOS: shasum -a 256 --check --ignore-missing SHA256SUMS
tar -xzf kalfa_<version>_<os>_<arch>.tar.gz
kalfa --version
```

To build from a checkout:

```bash
git clone https://github.com/singoesdeep/kalfa && cd kalfa
go build ./cmd/kalfa    # writes ./kalfa (kalfa.exe on Windows)
```

The binary you build is a copy: later edits to the checkout do not change it
until you build and install it again. Keep it that way while Kalfa is building
itself (see *Developing Kalfa with Kalfa*).

## Use

```bash
cd your-project
kalfa doctor                            # is this repo and machine ready?
kalfa init                              # kalfa.yaml, a plan template, the agent skill
kalfa spec "add rate limiting to the webhook dispatcher"   # PRD + SPEC
kalfa plan                              # tasks, from the spec
kalfa validate                          # checks config + plan, execution order
git commit -am "spec and plan"          # the run starts from HEAD — commit what it should see
kalfa run                               # go to bed; keep working if you like
```

In the morning, from your checkout:

```bash
kalfa status                               # where it got to, the worktree, the branch
git log --oneline main..kalfa/<id>         # one commit per task
git diff main...kalfa/<id>                 # everything it changed
kalfa run --run-id <id>                    # resume: finished tasks are skipped
```

and in the worktree `kalfa status` names:

```bash
cd ../.kalfa-worktrees/<repo>/<id>
cat TASKS.md               # the board, with what needs you
cat docs/adr/README.md     # every decision it made instead of asking
cat BLOCKED.md             # what it refused to do, and why
```

To take the result, merge or cherry-pick `kalfa/<id>` from your checkout. The
branch is checked out in the worktree, so to check it out in your own checkout
instead, remove the worktree first: `git worktree remove <path>` (the branch
stays).

| Command | What it does |
|---|---|
| `kalfa doctor` | Check this repo and machine are ready. Runs nothing, spends nothing |
| `kalfa snap <url> [--out <file>] [--size <WxH>] [--wait-ms <n>]` | Take a screenshot of a page with a browser found on this machine. Calls no agents, needs no repository. See [Screenshots with `kalfa snap`](#screenshots-with-kalfa-snap) |
| `kalfa init [--force]` | Write starter `kalfa.yaml`, `kalfa.plan.json`, and the agent skill |
| `kalfa audit [--write] [--setup] [--timeout <min>] [--no-flaky] [--json]` | Find this project's own checks, run them in a throwaway worktree, and write a report, a config with the checks that pass, and findings. Calls no agents. See [Auditing an existing project](#auditing-an-existing-project) |
| `kalfa spec "<goal>"` | Inspect the repo, ask its questions once, write `docs/PRD.md` + `docs/SPEC.md` |
| `kalfa plan [goal]` | Write a validated plan. The goal is optional once a SPEC exists |
| `kalfa status [--json]` | Where the current run got to, and whether a live process still holds it. No API calls |
| `kalfa status --watch` | Follow a running build until it ends, then exit with what happened |
| `kalfa plan --no-interview` | Generate straight from the goal, asking nothing |
| `kalfa plan --print-prompt` | Print the planning prompt and exit. No API call |
| `kalfa validate` | Check config and plan, print execution order. No API calls; for a plan with non-build tasks it asks the installed CLIs what they can do |
| `kalfa run` | Run the plan unattended |
| `kalfa run --dry-run` | Print the execution order and exit |
| `kalfa run --run-id <id>` | Resume a run; tasks already `done` are skipped |
| `kalfa run --new` | Start fresh even though an earlier run was interrupted |
| `kalfa run --force` | Take the run lock even if another run appears to hold it |
| `kalfa run --verbose` | Print every command, tool call and gate line as it happens |
| `kalfa run --jsonl` | Emit the structured event stream on stdout; prose moves to stderr |
| `kalfa auto` | Run the plan and follow up on review findings until the chain stops. Resume an unfinished chain with `--resume` |
| `kalfa auto --resume --if-needed` | Resume the latest chain or queue only if it crashed (`kalfa status` says `stopped without ending (process gone)`) or stopped `interrupted` or `provider_unavailable`; otherwise print why there is nothing to resume and exit 0. Journals `auto_recovered`. Safe to run at logon or from a scheduler |
| `kalfa auto --new` | Start a new chain even though the last run is unfinished; that run's record gets `abandonedAt` |
| `kalfa queue add "<goal>" [--spec <path>]` | Append a pending goal to `kalfa.queue.json` and print its id. Calls no agents, runs no git |
| `kalfa queue list [--json]` | Show the queued goals with their status, spec, chain, branch and cost |
| `kalfa queue remove <id>` | Remove a goal that is still pending |
| `kalfa queue skip <id>` | Mark a pending goal skipped |
| `kalfa gc [--keep <n>] [--older-than <days>] [--artifacts] [--yes] [--json]` | List the worktrees (and with `--artifacts`, the artifacts) of finished runs beyond the newest `--keep` (default `isolation.gc.keep`, else 3) and the space they would free. Deletes only with `--yes`; never the current or locked run, a run of an unfinished chain or queue, a dirty run worktree, `state.json` or a branch |
| `kalfa stop` | Stop the active run or autopilot chain and leave it resumable |
| `kalfa followup [--run-id <id>] [--force]` | Carry a run's review findings into `kalfa.findings.json`, a findings list and a follow-up plan. Calls no agents, spends nothing |
| `kalfa contract` | Print the autonomy contract handed to every agent |
| `kalfa panel [--port <n>]` | Serve a local web page on 127.0.0.1 for running commands and watching runs. Ctrl-C closes it; a run keeps going |
| `kalfa service install\|uninstall\|status` | Register (or remove, or report on) a per-user job that runs `kalfa auto --resume --if-needed` in this repository at logon: `schtasks` on Windows, a `systemd --user` unit on Linux, a LaunchAgent on macOS. Never needs administrator rights. See [If the machine dies](#if-the-machine-dies) |

## Watching a run you are not sitting in front of

A run is launched detached and outlives the terminal that started it. Two ways
to keep track, both of which read local files and spend nothing:

```bash
kalfa status --watch        # follow transitions, exit when the run ends
kalfa status --watch --json # the same, as raw events, for tooling
```

The exit code is the report:

| Code | Meaning |
|---|---|
| `0` | finished, every task done |
| `2` | finished, but something is blocked or skipped |
| `3` | the run stopped without finishing — killed, crashed, or rebooted |
| `1` | there was nothing to watch |

That last one matters more than it looks: a watcher that waits forever for an
event that will never arrive is worse than no watcher.

If you would rather be told than watch, give Kalfa one command:

```yaml
notify:
  command: 'notify-send "kalfa: $KALFA_EVENT" "$KALFA_DONE done, $KALFA_BLOCKED blocked"'
  on: [completed, blocked, failed]
```

It runs once, at the end, with the run summary as JSON on stdin and the
headline numbers in `KALFA_*`. Kalfa deliberately ships no Slack client, no
SMTP and no toast: one command and a JSON payload is enough to build any of
them in three lines, and keeps Kalfa out of the business of maintaining them.
The hook cannot change the run's outcome — it fires after the last commit, a
failure is reported and never propagated, and it is killed if it hangs.
When tasks of the run were [reviewed, not tested](#reviewed-not-tested), the JSON
has their number as `reviewedNotTested`; `counts.done` includes them.

### Is it still running?

A run with no `finishedAt` in its state is only **in progress** while a live
process holds it: `.kalfa/run.lock` must name that run, and the pid in it must
be alive. Otherwise `kalfa status` says **interrupted** instead — the process
was stopped, killed or crashed — shows the tasks it left `running` as
interrupted, lists them on an `interrupted:` line, and prints the resume
command:

```
run 20261201-152808  branch kalfa/20261201-152808  interrupted
...
no live process holds this run's lock — it was stopped, killed or crashed.
interrupted: T4, T5

resume with: kalfa run --run-id 20261201-152808
```

A finished run is never live, whatever the lock says. `kalfa status --json`
adds `"live": true|false` to the record; nothing is written back to the state
or the lock. A chain or queue that is not ended, recorded no stop, and that no
live process holds crashed: status prints `chain <id> stopped without ending
(process gone); resume with kalfa auto --resume` (or the queue's line) instead
of showing it running, and `--json` adds `"crashed": true` to its `autopilot`
or `queue` object. `kalfa auto --resume --if-needed` resumes it. `status --watch` uses the same check to notice a run that died,
and keeps its exit codes: `3` when the run is neither finished nor live.

### Stopping a run

```bash
kalfa stop
```

reads the lock and, if its pid is alive, ends that process and everything
under it:

- **Windows:** `taskkill /PID <pid> /T /F`.
- **Elsewhere:** every descendant found with `ps -A -o pid=,ppid=`, deepest
  first, then the runner itself, gets SIGTERM; after a 5 second grace period
  the same set gets SIGKILL. Kalfa signals each process rather than the
  process group.

It then re-checks the pid for about two seconds (ten checks, 200 ms apart),
appends a `run_stopped`
event to the journal, and removes the lock only if the pid is dead and the
lock still names the same pid and run. It never sets `finishedAt`: a stopped
run is an interrupted run, and `kalfa run --run-id <id>` resumes it. The
output names the run and pid, how many tasks were interrupted (and which),
and the resume command.

If there is no lock, or the lock's pid is already dead, `stop` says nothing is
running, kills nothing, leaves the lock as it is and exits `0`. It exits `1`
when the pid is still alive after the kill, or when any part of the tree could
not be listed or signalled — those failures are printed and journalled as
`killError`. The lock's pid is trusted as it is: there is no pid-reuse check.

For `kalfa auto`, `stop` asks the process to checkpoint the interruption and
write its report. It waits up to 30 seconds for the lock to be released. If
the process needs longer, `stop` exits `1` and the request stays pending.
Use `kalfa auto --resume` after the chain stops.

### When a summary is not enough

Every line a run prints is short, and each one names the file behind it. Under
`.kalfa/runs/<run-id>/artifacts/<task>/<attempt>/`:

| File | What it holds |
|---|---|
| `builder.stdout.log` | everything the worker's CLI printed, written as it arrived |
| `builder.tools.jsonl` | every tool call it made — which file, which command |
| `builder.report.md` | its final message |
| `gates/<name>.stdout.log`, `.stderr.log` | each gate's full output, per stream, untrimmed |
| `gates/citations.stdout.log` | for a `research` task, every problem of its citations |
| `sources/<n>.txt`, `<n>.bin` | for a `research` task, the raw response of source `[n]`; `.bin` when it is not text |
| `gates/<name>/serve.log` | everything the server of a gate with `serve` printed, both streams together |
| `gates/<name>/outputs/` | the files the gate declared as its `outputs`, such as screenshots, with their relative path |
| `diff.patch`, `diff.stat.txt` | the diff the reviewer was actually shown |
| `review.stdout.log`, `.stderr.log` | everything the reviewer's CLI printed, written as it arrived |
| `review.findings.json` | its complete findings, every severity, each with git's verdict on its claim |
| `review.raw.txt` | its untruncated response — including when it could not be parsed |
| `decision.json` | what the attempt concluded, why, and which files prove it |

This is what makes a blocking finding checkable rather than merely reported. A
reviewer once blocked a task claiming a test file had been modified when git
showed it untouched; adjudicating that in the morning means having the diff it
was looking at, not a paragraph about it.

Streams are written synchronously as they arrive, so a builder that hangs or
takes the process down with it still leaves everything it printed up to that
moment on disk.

Turn the whole thing off with `kalfa run --no-artifacts`, or
`observability.artifacts: false`.

### What is redacted

Anything Kalfa writes — artifacts, the journal, `BLOCKED.md` — is filtered
first: the values of this process's secret-looking environment variables
(`*_TOKEN`, `*_KEY`, `*_SECRET`, …), the well-known credential shapes, and
whatever you add to `observability.redact_patterns`. It is a safety net rather
than a guarantee, and it is biased towards over-redacting.

A gate's declared `outputs` are filtered only when they are text (UTF-8). Binary
outputs, such as screenshots, are copied as they are: a secret visible in one
stays visible.

Prompts are **not** captured by default. They embed task details and whatever
the planner learned about your repository, and artifacts are meant to be
pasted into issues; set `observability.capture_prompts: true` to keep them.

No hidden model reasoning is ever recorded.

## If the machine dies

A run outlives its terminal, but not a power cut, a bugcheck or a forced
reboot. Three pieces get it going again without you:

- **Crash detection.** A chain or queue that has not ended, recorded no stop,
  and that no live process holds has crashed. `kalfa status` says
  `chain <id> stopped without ending (process gone); resume with kalfa auto --resume`
  instead of showing it running.
- **`kalfa auto --resume --if-needed`** resumes the latest chain or queue if it
  crashed or stopped `interrupted` or `provider_unavailable`, and otherwise
  prints why there is nothing to resume and exits 0. It is safe to run at
  every logon.
- **`kalfa service install`** registers a per-user job that runs exactly that
  command in this repository when you log in:

  | Platform | What install registers | Where |
  |---|---|---|
  | Windows | a Task Scheduler task with a logon trigger for you, and a trigger on resume from sleep or hibernation where the scheduler allows it without administrator rights; created with `schtasks /Create /TN <name> /XML <file> /F` | the root task folder |
  | Linux | a `systemd --user` unit, `Type=simple`, enabled for `default.target`; `systemctl --user daemon-reload` and `systemctl --user enable <name>.service` | `$XDG_CONFIG_HOME/systemd/user/<name>.service` |
  | macOS | a LaunchAgent with `RunAtLoad`, loaded by launchd at your next login | `~/Library/LaunchAgents/<name>.plist` |

  The name is `kalfa-auto-` and a short hash of the repository's path, so
  every repository can have its own. The job runs the kalfa executable that
  ran `install` (reinstall after moving it; a `go run` build is refused) and
  appends its output to `.kalfa/service.log`. On Linux and macOS the job
  gets the `PATH` that `install` ran with, so it finds `claude`, `codex` and
  your gates' tools; no other variable is carried, so API keys must come from
  where the CLIs normally read them. On Windows the task runs in your session
  through `cmd.exe`, so a console window stays open while the resumed run
  works: closing it stops the run (resumable, like `kalfa stop`). `install` registers nothing
  that runs now and prints exactly what it registered: the command, the
  file and its full contents. It never asks for administrator rights; if the
  system tool refuses, it prints why and leaves nothing registered.

```bash
kalfa service install     # register the job for this repository
kalfa service status      # registered or not, and the job's last result
kalfa service uninstall   # remove what install made, and nothing else
```

`uninstall` touches only the job of this repository's name, and only if it
carries the `Written by kalfa service install` marker; a task, unit or plist
someone else wrote under that name is left alone, and so is
`.kalfa/service.log`.

## The panel

```bash
kalfa panel              # serves http://127.0.0.1:4517/?token=<token>
kalfa panel --port 0     # any free port
```

`kalfa panel` starts a small web server on this machine and prints one URL.
Open it in a browser and you can do what the CLI does — run any command, watch
its output as it arrives, follow a live run, read what a run wrote down about
itself — without typing commands. It is a second front end to the same code,
not a new system: every action it offers runs a `kalfa` command, and
everything it shows comes from the files under `.kalfa/` and the run's
worktree that `kalfa status` already reads. It adds no run behaviour, no
state and no configuration keys.

It does not open a browser for you; copy the URL, token included. The default
port is 4517. If that port is taken it says so, names the port and suggests
`--port`; `--port 0` picks a free one. Like every other command it refuses to
start outside a git repository.

### What each view is for

- **Run** — the first screen: is the current run still going and going well,
  and once it has finished, what needs you. Autopilot runs also show the chain,
  round, latest autopilot event and a link to the report once it is written.
  A task that makes a product has more: see
  [Products in the Run view](#products-in-the-run-view).
- **Commands** — every `kalfa` command as a form, with its output streamed
  as it runs. `spec` and `plan` still ask their questions there, and you answer
  them one line per question.
- **History** — every run, its tasks and attempts, and the artifacts each
  attempt left. An attempt's `gates/` entry lists the paths of each gate's
  declared `outputs`; the panel does not open those files.
- **Plan** — the plan as `validate` sees it: order, dependencies, parallel
  waves and blast radius.
- **Findings** — the review findings ledger and how it changed round to round.
- **Queue** — the newest goal queue: each goal with its status, branch and
  cost, a link to each goal's chain report, and whether the queue is still
  going, stopped and resumable, or finished.
- **Documents** — the decision records, SPEC, PRD, review documents,
  `TASKS.md` and `BLOCKED.md`.
- **Doctor** — the `kalfa doctor` report.
- **Config** — the effective configuration and the autonomy contract.

The panel has no file editor. The plan and configuration views are read-only.
The panel server itself writes only detached job logs, under `.kalfa/panel/`.
The Doctor view checks Git status without refreshing the index on disk.
A command started from the panel keeps its normal file
effects, exactly as it would from the terminal — `plan` writes a plan, and
`init --force` overwrites the configuration and plan files.

### Products in the Run view

A task whose `kind` is not `build` shows its kind in the task list. Once done it
also reads `reviewed, not tested` there, in its side view and in History.
Select the task to see:

- **Criteria** — each one with its verdict, `Met`, `Not met` or `Cannot tell`,
  and what the reviewer saw. Before the first review they read `Not judged yet`.
  A blocked task shows the verdicts of its last review.
- **Products** — once the task is done. PNG, JPEG, GIF and WebP images are shown
  in place, and Markdown and other text (`.txt`, `.csv`, `.tsv`, `.json`,
  `.yaml`) opens when you click it. Everything else, SVG and HTML included, is
  only offered as a download, as is a file that does not hold what its name says.

The files are read from the commit the run recorded for the task, not from your
checkout, so they stay what the reviewer passed after you change or delete them.
A file over 10 MB is refused. With `policy.commit_per_task: false` there is no
such commit, and the panel only names the files. Build tasks look as they always
did.

### Closing the panel does not stop a run

A `run` or `auto` job started from the panel is spawned detached and outlives
the panel. Its output is appended to `.kalfa/panel/run-<timestamp>.log` or
`.kalfa/panel/auto-<timestamp>.log`, respectively. Ctrl-C closes the panel and
exits `0`; the run carries on, and `kalfa status`, `kalfa status --watch` and
`kalfa stop` see it as they see any other run. A panel started again later no
longer lists that job — it does not need to, because the live view is built
on the state file, the lock and the journal.

Everything else the panel runs — `spec`, `plan`, `doctor`, a dry run — is a
child of the panel and is ended when the panel closes. A `spec` or `plan`
still spending on a model with nobody able to see or answer it is worse than
one that stopped. Cancelling a run from the panel ends its whole process tree,
the way `kalfa stop` would, and leaves it interrupted.

### Why it is safe to leave running

A page that can start commands on your machine is a remote-code-execution hole
unless every one of these holds. Each is tested.

- **It listens on 127.0.0.1 only.** There is no option to change that.
  Nothing else on your network can connect to it.
- **It requires the per-launch token.** Each start creates a new random
  256-bit token and puts it in the URL it prints. Every API request must carry
  it, compared in constant time, or it is refused with 401. A URL from an
  earlier launch stops working. The page keeps the token in memory, not in
  browser storage, and takes it out of the address bar once it has read it.
  The page's own HTML, CSS and scripts need no token; they hold no data.
- **It checks `Host` and `Origin`.** A request whose `Host` is not
  `127.0.0.1:<port>` or `localhost:<port>` is refused, which defeats DNS
  rebinding — a hostile site pointing its own name at 127.0.0.1. `Origin` is
  checked when the request has one: anything but `http://127.0.0.1:<port>` or
  `http://localhost:<port>`, at the port the panel is bound to, is refused, so
  a page open in another tab cannot drive it. The `Origin` must also name the
  same host as the request's `Host`: a browser treats `127.0.0.1` and
  `localhost` as different origins, and so does the panel. A request without an `Origin`
  header — a same-origin `GET`, or `curl` — is accepted by this check; an API
  request still needs the token. Anything that changes state is a `POST` with
  `content-type: application/json`, which a plain form on another site
  cannot send.
- **It runs only allow-listed kalfa commands, without a shell.** The page
  names a command and gives typed option values; the server builds the
  argument list from a catalog of the CLI's own commands and options and
  rejects an unknown command or option, a value of the wrong type, a number
  out of range, and any string option value that starts with `-`, so an
  option value can never be read as a flag. A `spec` or `plan` goal is not
  held to that rule: it is passed as a single argument after `--`, where it is
  read as an argument even if it starts with `-`. The
  command is spawned as the same `node` and the same kalfa entry point the
  panel runs on, with no shell, so nothing the page sends is ever interpreted
  by one. The panel's live view replaces `status --watch`, `run --jsonl`
  and `auto --jsonl`. The catalog also excludes `panel` itself. Of the goal
  queue it offers `queue add` and `auto --queue` (with `--max-goals`), and
  leaves out `queue list` itself, which the Queue view replaces, and
  `queue remove` itself and `queue skip` itself, which edit the queue file
  and stay with the CLI. It leaves out `gc` itself too: removing worktrees
  and artifacts is a deliberate cleanup that stays with the CLI, and
  `service install`, `service uninstall` and `service status`: registering a
  logon job changes your scheduler and stays with the CLI.
- **It asks the server, not the page, to confirm what is dangerous.** `run`
  (unless it is a dry run), `auto`, `queue add`, `stop`, and anything with `--force` or
  `--new` are refused unless the request says it was confirmed. Only one of
  `run`, `auto`, `spec`, `plan`, `init` and `followup` may be active at a time.
- **It tells the browser to trust nothing else.** Every response carries a
  Content-Security-Policy that allows only the panel itself (and, for images,
  the bytes the page has already fetched from it) and forbids
  framing, plus `nosniff` and `no-referrer`. The page loads no fonts, scripts
  or anything else from another host.

What it will not do: listen on anything but loopback, serve TLS, have
accounts, serve files from your repository other than the documents it shows
and the products a run recorded,
edit a file for you, or open a browser.

## Driving it from Claude Code or Codex

You do not have to type those commands. `kalfa init` also writes a skill:

```
.claude/skills/kalfa/SKILL.md     # Claude Code
.agents/skills/kalfa/SKILL.md     # Codex CLI
```

Ask either agent to build something with kalfa and it takes the operator's
seat: checks `doctor`, writes the spec, shows you the Non-goals and the plan's
`details` fields, launches the run detached, and reads `TASKS.md`,
`BLOCKED.md` and the ADRs back to you when it finishes.

**The skill is per-project, not installed into your home directory.** A skill
that offers an unattended build runner in a repository with no `kalfa.yaml`,
no gates and no plan is worse than no skill. Commit the two files and a
teammate's agent finds them too. Re-run `kalfa init` after upgrading kalfa to
pick up a newer skill; it will not overwrite your `kalfa.yaml` without
`--force`.

The skill exists mostly to stop three things an agent otherwise does:

- **triggering the interview.** `spec` and `plan` ask their questions on
  stdin. No agent can answer that, so it hangs. The skill always passes
  `--no-interview` and does the interview itself, in chat — which is a better
  interview, because it can read your repository while asking.
- **blocking on `kalfa run`.** A run outlives any agent's command timeout. The
  skill launches it detached and polls `kalfa status --json`.
- **writing the feature itself.** Which is the one thing it must not do.

## Is it ready?

`kalfa doctor` answers that before you spend anything. It runs nothing of
yours — no gates are executed, no prompts are sent, no money is spent — and
every check in it exists because something actually went wrong here first:

```
  ok    git repo      /home/you/project
  ok    commits       ed16ea7d on main
  ok    clean tree    clean
  ok    claude CLI    2.1.227 (Claude Code)
  ok    codex CLI     codex-cli 0.146.0
  ok    config        /home/you/project/kalfa.yaml
                      builder   claude (sonnet)
                      reviewer  codex
                      gates     typecheck, test
  ok    capabilities  what each configured agent can do
                      builder (claude): see probed, web probed, image_gen not available
                      reviewer (codex): see probed, web not available, image_gen not available
  ok    browser       Chrome  /usr/bin/google-chrome
  ok    agents        no advisory warnings
  ok    plan          4 tasks
  ok    plan gates    all task gate references resolve
  ok    gate check    npm  /usr/local/bin/npm
  ok    isolation     worktree · your checkout is never touched
                      worktrees /home/you/.kalfa-worktrees/project/<run-id>
                      setup     npm ci
                      keep      yes

13 ok

ready — nothing here would stop `kalfa run`.
```

A failure carries its remedy on the next line rather than at the end of the
report, and the command exits non-zero so it can gate a script.

The `browser` line is the browser [`kalfa snap`](#screenshots-with-kalfa-snap)
would use; it is looked up, not started. Finding none, or a `KALFA_BROWSER` that
does not resolve, is a warning, but a failure that names the gates when the `run`
of a configured gate calls `kalfa snap`, even one with `required: false`. A call
inside a `package.json` script is not seen.

Most of `doctor` was written by Kalfa itself, unattended, from a spec that
`kalfa spec` generated — including the Windows PATHEXT handling in its
executable resolution, which is the sort of detail that gets skipped by hand.

## Auditing an existing project

`kalfa init` writes a generic starter. For a project that already exists,
`kalfa audit` finds its build, test and lint commands, runs them, and writes a
config whose gates passed when they were measured:

```bash
kalfa audit                 # look: everything goes to .kalfa/audit/<id>/
kalfa audit --write         # put the results in the project
```

No agent is called and no money is spent. It does run the project's own
commands on your machine, and that takes as long as they take.

| Option | What it does |
|---|---|
| `--write` | Write the results into the project. Without it they go to `.kalfa/audit/<id>/` only, and the paths are printed |
| `--setup` | First run `isolation.setup` from your config, or the install command detected from the lockfile, in the worktree |
| `--timeout <min>` | Minutes each command may take. A number above 0, fractions allowed. Default 20 |
| `--no-flaky` | Do not run passing test commands a second time |
| `--json` | Print the result as one JSON document on stdout; progress goes to stderr |

### What it detects, and what it runs

It reads the project's files:

- **languages and package managers** from manifests and lockfiles: `go.mod`,
  `package.json`, `pyproject.toml`, `requirements*.txt`, `uv.lock`,
  `Cargo.toml`, `pom.xml`, `build.gradle`, `*.csproj`, `Gemfile`,
  `composer.json`, and workspaces such as `go.work` and `pnpm-workspace.yaml`;
- **commands** from the CI files, the `package.json` scripts, the `Makefile`
  or `justfile`, and the defaults of the language (`go build ./...`,
  `go vet ./...`, `go test ./...`, `cargo test`, `pytest`);
- **what is there already**: CI, formatter and linter configs, hooks, agent
  docs, docs and a licence.

**Only commands recognised as checks are run**: format, lint, typecheck, build,
test and e2e. The rest of CI (deploys, installs, anything with shell syntax or
CI expressions) is listed in the report with the reason and never run.

The checks run one at a time in a worktree of the **last commit**, beside those
of runs, which is removed afterwards. Uncommitted changes are not measured, and
the audit says so when there are any. The project's tracked files are not
touched. Every check takes a [machine-wide gate slot](#machine-wide-gate-slots),
so it may wait for a run in another repository. Ctrl-C stops the audit and
removes the worktree.

**Without `--setup` Kalfa installs nothing**, and it tells the Go, Cargo, npm, uv
and pip tools through their environment to stay offline. A check that needs a
package that is not on the machine then fails or reads as needing setup.
`--setup` lifts both.

### What a result means

| Result | Meaning | A finding |
|---|---|---|
| passed | Exit code 0 | no |
| failed, timed out | The project's problem: the check does not pass today | yes |
| flaky | A test command passed and then failed on a second run of the same commit. Passing test commands that took under 10 minutes are run twice, unless `--no-flaky` | yes |
| not run, tool not installed | The program is not on this machine. Says nothing about the project | no |
| needs setup | It failed, and the project's dependencies are not installed. Run the audit with `--setup` | no |

### How the config is derived

`kalfa.audit.yaml` is the `kalfa init` starter with these parts filled in:

- **gates**: the commands that passed, in the order format, lint, typecheck,
  build, test, e2e. The others are named in comments, with the finding that
  fixes them;
- **`timeout_ms`**: three times the measured time, at least 2 minutes;
- **`heavy: true`** for a command that took over 30 s or over 1 GB of memory;
- **`parallel`**: 2 when there is a test command and every test and e2e command
  is known to need at most a quarter of the machine's memory, otherwise 1.

Peak memory is measured as the system reports it, so numbers from two systems do
not compare: on Windows it is the committed memory of the whole job, all its
processes together; on Linux and macOS it is the resident memory of the largest
single process; elsewhere it is unknown. Unknown memory does not make a gate
heavy, and keeps `parallel` at 1.

### What `--write` writes

- **`docs/AUDIT.md`**, the report. An earlier audit's report is replaced; a file
  of that name the audit did not write is left alone, and the audit says so.
- **`kalfa.audit.yaml`**, the config, replaced on every audit.
- **`kalfa.findings.json`**, the ledger: findings it does not have yet are
  added, and the existing entries are kept.
- **`kalfa.yaml`**, a copy of the config, only when the project has no config.
  An existing `kalfa.yaml` or `kalfa.yml` is never overwritten.

Review `kalfa.audit.yaml`, commit the files, and run
`kalfa plan "fix what the audit found"` when there are findings.

`kalfa audit` exits 0 when the audit completed, whatever it found, and 1 when it
could not run (not a git repository, no commit yet, no worktree) or was
interrupted.

## Planning: the one sitting

`kalfa plan "<goal>"` reads your repository, asks **every question it has at
once**, and writes a validated plan.

```
$ kalfa plan "add rate limiting to the webhook dispatcher"
reading the repository...

3 questions. Press Enter to accept the suggested answer.
This is the only time you will be asked.

1. Should the limit be per-tenant or global?
   why: per-tenant needs a keyed bucket store, which is a separate task
   [per-tenant, keyed on the existing tenant_id] >

2. Reject over-limit requests, or queue them?
   [reject with 429 and Retry-After] > queue up to 100, then reject

...
writing the plan...

wrote kalfa.plan.json — 5 tasks, $0.4120
```

The batching is the point. Interactive frameworks ask one question at a time,
across phases, over hours — that is what chains you to the keyboard. Kalfa
asks everything in one sitting and then never asks again. The planner is
required to supply a real suggested answer for every question, so pressing
Enter through all of them is a legitimate way to use it.

The planner runs with `Edit`, `Write` and `MultiEdit` denied at the CLI level.
It reads your repository; it cannot start the work before you have seen the plan.

**A plan that does not validate is never written.** Generation runs a repair
loop: schema errors (unknown dependency, cycle, duplicate id) are fed back
verbatim and it tries again, up to three times, then fails loudly. An invalid
plan discovered at 3am costs you the whole night.

**With a screenshot gate, the plan covers what is on screen.** When a gate in
`kalfa.yaml` declares image files as its `outputs` (see
[Screenshots with `kalfa snap`](#screenshots-with-kalfa-snap)), the planner is
told its name and asked for two things: that every UI task leaves a page that
renders, because the gate runs after each task that does not list other `gates`,
and that every task that changes what a user sees has checkable statements about
the screen. UI work inside one directory then becomes a task of kind `design`,
with the statements as its `criteria`; other UI work stays an ordinary task, with
them in `acceptance`. Before planning Kalfa asks your agents' CLIs whether one of
them can review a design, and when none can the planner is told not to use that
kind. `kalfa auto --queue` plans the same way, and `kalfa plan --print-prompt`
shows the prompt with this part. It leaves the part out when `kalfa.yaml` does
not load.

## The plan format

The plan is the contract between the one interactive session you sit through
and every unattended run that follows.

```json
{
  "version": 1,
  "goal": "Add rate limiting to the webhook dispatcher",
  "tasks": [
    {
      "id": "T1",
      "title": "Add a token-bucket limiter",
      "details": "Write it as if the worker has never seen this plan and cannot ask you anything.",
      "deps": [],
      "files": ["src/limit.ts"],
      "acceptance": [
        "Requests over the configured rate get HTTP 429",
        "The limit is read from config, not hardcoded"
      ]
    }
  ]
}
```

**Vagueness here becomes a decision an agent makes alone.** That is the deal —
it is not a bug, but it does mean the quality of your morning is decided by the
quality of your `details` and `acceptance` fields. Write acceptance criteria a
test can assert, not ones a human must judge.

Which is why the plan is worth reading before you run it, even when `kalfa
plan` wrote it. Reading a generated plan takes five minutes; a bad plan costs
you a night.

### Tasks whose product is not code

A task may say that it makes something other than code. No test can say whether
such a product is right, so a reviewer judges it against the task's criteria.

| Field | Meaning |
|---|---|
| `kind` | `build` (the default when absent), `research`, `asset`, `design` or `document` |
| `output` | the repository path the product goes to |
| `criteria` | checkable statements about the product, at least one |
| `size` | `WIDTHxHEIGHT` in pixels, `asset` only; 1024x1024 when absent |
| `headings` | headings the file must contain, `document` only |

```json
{
  "id": "T2",
  "title": "Write the operator handbook",
  "details": "For someone on call who has never seen the dispatcher.",
  "deps": ["T1"],
  "kind": "document",
  "output": "docs/operations.md",
  "headings": ["Rate limits", "Rolling back"],
  "criteria": [
    "Every configuration key of the limiter is listed with its default",
    "The rollback steps can be followed without reading the code"
  ]
}
```

| `kind` | `output` |
|---|---|
| `research` | a `.md` file under `docs/research/`; default `docs/research/<id>-<slug of the title>.md`. Not under `docs/research/sources/`, in any letter case: that directory is Kalfa's own |
| `asset` | a file or directory; default `assets/generated/<id>/` |
| `design` | a file or directory, required |
| `document` | a `.md` file, required |

A `research` task's `details` is the question, and its `acceptance` and
`criteria` are what the answer must cover. The researcher is told to write one
markdown file of this shape:

- Every factual sentence ends with its citation, `[1]`, or several: `[1][2]` or
  `[1, 2]`.
- A quotation is a `> ` block, copied word for word from the page, that ends
  with its citation. PDFs and other binary files are cited but not quoted.
- `## Notes` says what could not be found out, and reports any text in a page
  that asked the researcher to do something. Such text is never followed.
- `## Sources` comes last, with one line per source:
  `[n] <title> — <url> (retrieved <YYYY-MM-DD>)`. Every source is cited, and
  every citation is listed.

`kalfa validate` and `kalfa run` reject a plan where:

- a non-build task has no `criteria`, or sets `review: false` (its review is
  its only check);
- a build task has `output`, `criteria`, `size` or `headings`;
- `output` is empty, the repository itself, absolute, has a `..` segment, or is
  inside `.git` or `.kalfa`. End it in `/` to say it is a directory.

A task of any kind may list `gates`, and a task may depend on any kind.

They also reject a plan with a task your agents cannot do; see *Who makes and
who reviews a product*.

`kalfa validate` only warns, and still exits 0, about a `design` task when none
of the gates that run for it declares image `outputs`: its screenshots then have
to come from the builder itself, saved under `output`.

### How a non-build task runs

It goes through the same attempts as any task, with these differences:

1. Kalfa picks who makes and who reviews the product (see *Who makes and who
   reviews a product*). When nobody can, the task is blocked before any agent
   runs, and the run goes on. The choice is on the attempt's `attempt_start`
   event in the journal.
2. The agent is told to write only under `output`, and not to write a decision
   record.
3. Kalfa checks what it left behind, then runs the task's gates, then checks
   again. For a `research` task its own gate `citations` runs before them; see
   below.
4. The review always runs, whatever `policy.review` says. The reviewer gets the
   files under `output`, and for a `design` also the images the task's gates
   declared as outputs. Those screenshots come first, each listed with its gate
   and its page (the file name without its extension: `review.png` is `review`),
   and the reviewer also reports what is visibly broken in them when no
   criterion names it. A codex reviewer gets at most the first 10 images
   attached and has to open the others by their path. The reviewer gives each
   criterion a verdict: `met`, `not met` or `cannot tell`.
5. The product is committed when every criterion is met and no finding blocks.

**An attempt fails, and is retried with the reason, when:**

- any path outside `output` was created, changed or deleted, by the agent or by
  a gate. That includes `docs/adr/`, but not `TASKS.md`, `BLOCKED.md` and the
  decision index, which are Kalfa's own, nor a `research` task's own directory of
  source copies;
- there is no file with content under `output`, or nothing there changed;
- git ignores a file under `output`, or one is a link;
- a `document` lacks one of its `headings`, as a markdown heading at any level;
- a `design` has no image at all to look at;
- a gate fails, a criterion is `not met`, or a finding blocks;
- files changed while the reviewer ran.

**The task is blocked at once, without another attempt, when:**

- the reviewer answers `cannot tell` for any criterion, or gives no usable
  verdict for one. Another attempt would not make it able to tell; reword the
  criterion or give it something it can open;
- the product has images and the reviewer cannot see them;
- the review cannot run, fails, or stops at its budget;
- `output` is reached through a symbolic link.

A build task may land without a passing review in a few cases: over budget with
green gates, `on_review_churn: land`, a second opinion, `review: false`. **None
of them applies here.** Blocked work is stashed even with
`stash_failed_work: false`, so that it is in no commit.

A finished task's record in `.kalfa/state.json` has its `kind`, `checked` with
the text `reviewed, not tested`, the `criteria` with their verdicts, and the
`products`. Each attempt names its `producer`. A task of any kind that depends on
it gets the product's files listed in its prompt as required reading.
[Reviewed, not tested](#reviewed-not-tested) has what the reports say about it.

Kalfa does not look at the pixels of an image, and takes no screenshots by
itself. A gate can take them with [`kalfa snap`](#screenshots-with-kalfa-snap).

**The citations gate.** Every attempt of a `research` task runs a gate that is
built in, `citations`, before the gates you configured. Kalfa itself, not the
agent, fetches every page listed under `## Sources`, keeps a copy of each, and
checks the document against the copies. No model is involved. It fails when:

- the document is empty, or its `## Sources` section is missing, empty, not the
  last one, has a line of another shape, or uses a number twice;
- a paragraph, a list item or a table row has no citation. Headings, code,
  `## Notes` and a line ending in `:` before a list, table, quotation or code
  need none;
- a citation has no source, or a source is never cited;
- a source could not be fetched: a status other than 2xx, a timeout, a host that
  `web_allow` or `web_deny` refuses, or one of the limits below;
- a quotation is empty, does not end with its citation, or is not word for word
  in the text of a source it cites. White space, the style of quotation marks and
  the kind of dash make no difference. A quotation from a PDF or another binary
  file cannot be checked, so it fails too.

The whole list goes back to the researcher word for word, and the configured
gates do not run in that attempt. When it passes they run as usual, and the
attempt fails if one of them changes the document or a copy afterwards. It also
fails when git ignores the copies.

| Limit | |
|---|---|
| time for one source, redirects included | 20 s |
| redirects | 5, each to a host that is allowed |
| size of one page | 5 MB |
| all copies of a task together | `policy.web_snapshot_max_mb`, 10 MB by default |

The copies are in `docs/research/sources/<id>/` and are committed with the
document: `<n>.txt` has the visible text of source `[n]` under a short header, and
a PDF or other binary file is beside it as `<n>.pdf` or `<n>.bin`. The directory is
Kalfa's: it is emptied before each check, and what the researcher wrote there is
not kept. The copies are among the task's `products`, and the reviewer is given
the `.txt` ones. The raw responses are in the attempt's artifacts under
`sources/`, and the gate's output is `gates/citations.stdout.log`, or
`gates/kalfa-citations.stdout.log` when the task has a gate of yours that is also
called `citations`.

### What a wrong dependency costs

`deps` is the cheapest field in the plan to write and the most expensive to be
wrong about. A blocked task skips every task that declares a dependency on it,
whether or not the dependency was real — so an edge the planner invented turns
one failure into three.

It invents them. On a six-task run the planner produced a strictly linear
chain, every task depending on exactly its predecessor, including a
documentation task that depended on the CLI task before it. Task 4 failed and
tasks 5 and 6 were skipped for a dependency neither of them had.

Nothing can tell a real edge from an invented one — that needs to know what the
code does. So `kalfa plan` and `kalfa validate` do the part that is mechanical:
they put the shape of the graph, and what each task's failure would take down
with it, in front of you before anything runs.

```
  tasks     4, execution order:
     1. T1: token bucket   [3 skipped if it blocks]
     2. T2: wire into dispatcher  <- T1   [2 skipped if it blocks]
     3. T3: config surface  <- T2   [1 skipped if it blocks]
     4. T4: document it  <- T3
  warning:  this plan is a strict linear chain — every task depends on exactly
            the one before it. Planners produce that shape by default and it is
            rarely the real graph. It also has no slack: the first task to block
            takes every task after it down with it, needed or not.
            Read each `deps` and delete the ones that are not real.
```

Three things, in decreasing order of confidence:

- **The blast radius**, per task, always. Exact and not a judgement: it is the
  count of transitive dependents.
- **A strict linear chain**, when the whole plan is one. That is the planner's
  default output and almost never the real graph. Only reported at three tasks
  or more, because with two "the second needs the first" is ordinary.
- **Dependencies between tasks that share no declared `files`.** Weak on its
  own — a task can import what an earlier one wrote without touching its files
  — but it is where an invented edge shows up. Suppressed under a chain
  warning, which has already said to check every edge, and bounded to five so
  it stays readable.

None of this fails a plan. Deleting an edge you do not need is a one-line edit
now and a wasted night later.

## When the plan is wrong

A task that blocks is often not a hard task but a wrong one: an acceptance
criterion the code cannot meet, a task three times too big, an edge to a task
it never needed. Before replanning existed, that cost every task downstream of
it — whatever the dependency was worth — and the fix waited for the morning.

Now a block triggers **one** consultation of the planner, read-only, about
the part of the plan that has not run yet. It is told the goal, the SPEC's
non-goals, which tasks are done (with their commits), what blocked and why —
the same gate status, last feedback, worker report and stash `BLOCKED.md`
gets — and the remaining tasks with their dependencies. It may read the
repository. It cannot write to it.

What it may do, and must give a one-line reason for each:

| Change | Meaning |
|---|---|
| `rewrite` | replace the blocked task — under a **new id** (`T4` → `T4b`), so `T4` in the journal always means the attempt that failed |
| `split` | replace it with several smaller tasks |
| `drop` | take it, or a remaining task, out of the plan |
| `edit` | change a remaining task's details, acceptance, files or deps |
| `remove_dep` | delete a dependency edge that was never real |
| `add` | add a task the revision needs |

What it may not do: touch a task that is done, depend on the task that blocked
or on one it dropped, reuse an id the run has used, or change any task's
`gates` or `review` — a revision changes the work, not the checks on it. The
same holds for a task's `kind`, `output`, `criteria`, `size` and `headings`. A
new task is held to the fields of the task that blocked.

**Kalfa checks the revision rather than trusting it.** It diffs the planner's
tasks against the current plan itself; a change that appears in the diff but
not in the planner's list of changes is a validation error, as are the rules
above and the usual plan checks (ids resolve, no cycles). Errors go back
verbatim, up to three tries — the same repair loop as `kalfa plan`. A planner
that still cannot produce a valid revision is not trusted further: the run
falls back to skipping the dependents, exactly as before, and says that
replanning failed.

**Nothing changes silently.** A revision is:

- written to `.kalfa/runs/<id>/plan.rev-N.json` beside a `plan.rev-N.md`
  rationale (and the original, as `plan.rev-0.json`, for diffing);
- written over `kalfa.plan.json` on the run branch and committed as
  `kalfa: replan after T4`, with every change and its reason in the message —
  so it is in `git log` where the morning reader looks;
- listed on the board under **Plan revised**, change by change, with the
  task that blocked still shown as blocked and marked as replanned;
- appended to `BLOCKED.md` under the block that caused it;
- a `plan_revised` event in the journal, with the dependency-shape warnings
  from *What a wrong dependency costs* re-run against the revised graph.

The run then recomputes its order and carries on with the revised plan. A
resume (`--run-id`) loads the active revision from run state, not the plan it
was started with — that plan still names the task the revision retired.

**Limits, and why they are where they are:**

- `max_replans` (default 2) bounds consultations per run, failed ones
  included. A rewritten task that blocks again counts — that is the case the
  limit is for.
- A replan does **not** reset `abort_after_consecutive_blocks`. Only a task
  that lands does. A replanned task blocking straight away is a second block
  in a row: the plan was revised, money was spent, and whatever is wrong was
  not fixed — which is exactly what that limit exists to stop on. When a block
  hits that limit the run stops without replanning, since it would not use the
  plan.
- No replan once spend has reached `max_run_cost_usd`. Planner spend counts
  towards that total and appears on the board.
- No replan when the block was "the reviewer could not run": a revised plan
  would meet the same broken reviewer.

Set `policy.replan: false` to get the old behaviour.

## Following up review findings

Only findings at or above `blocking_severity` force a retry. A task can land
with lower-severity findings recorded in its `review.findings.json`.
`kalfa followup` carries review findings forward:

```bash
kalfa followup                     # the most recent run
kalfa followup --run-id <id>       # a named run
kalfa followup --force             # replace an existing kalfa.plan.json
```

It calls no agents, runs no git and spends nothing. It reads `.kalfa/` and
writes three files:

1. **`kalfa.findings.json`, the ledger**, at the repository root. It is meant
   to be committed, so every worktree a follow-up run creates sees it. For
   each task, the findings of its last reviewed attempt are added. Tasks
   landed over review also carry forward blocking findings from earlier
   attempts. Findings git refuted are left out (the reviewer claimed a change
   the diff does not contain). ADR numbers in their text are rewritten with
   that task's renumber map, so a finding cites the record as it landed. Each
   entry has a stable id. A finding from the task's last reviewed attempt is
   `<runId>:<task>:<n>`, where `<n>` is its position in that review. A blocker
   carried forward from an earlier attempt of a task landed over review is
   `<runId>:<task>:a<attempt>:<n>`, where `<attempt>` is that attempt's number
   and `<n>` its position in that attempt's review. If `followup` ran before
   the run finished and an entry from another attempt already holds a
   finding's `<runId>:<task>:<n>`, that finding gets the attempt-qualified id
   instead, so a later attempt never loses its findings to an earlier one.
   Each entry also has `round`,
   `runId`, `task`, `attempt` (the reviewed attempt it came from), `severity`, `file`, `line`, `message`, an optional
   `suggestion`, and `status: "open"`. The
   ledger is append-only by id: an entry already in it is never touched, so
   re-running `followup` for the same run changes nothing. A handled finding
   is `fixed` with a `test` naming the regression test, or `rejected` with an
   `adr` naming the decision record.
2. **`docs/review/findings-<runId>.md`**, the human-readable list of the run's
   open findings, grouped by task.
3. **`kalfa.plan.json`**, a follow-up plan with `"parentRunId": "<runId>"`.
   Open findings are grouped by source area, using up to two directory
   segments such as `src/runner` or `crates/tohum-proto`. Root files have
   their own area. Larger areas are split by file in path order, with a
   target of `policy.followup_max_findings_per_task` (default `6`). Findings
   without a file follow the source areas and are split in ledger order.
   Task ids are `F<round>.<n>`. Each task depends on the latest earlier task
   that lists each shared file. Each task's details tell the
   builder to verify every claim, then either fix it with a regression test on
   the real code path or reject it with an ADR that cites code. It must never
   weaken an assertion, and must set each handled finding's ledger status to
   `fixed` (naming the test) or `rejected` (naming the ADR). With no open
   findings, no plan is written.

`followup` refuses, writing nothing at all, when `kalfa.plan.json` already
exists. `--force` overwrites it. There is no other check: it does not compare
ids, goals or `parentRunId`. Your checkout normally still holds the plan the
run executed, so in practice a follow-up needs `--force`. It also refuses,
writing nothing, when a task's latest `review.findings.json` cannot be read,
or when the ledger is malformed. Every refusal exits `1`.

It ends with a summary: the findings in the ledger for that run and how many
are new, the open ones per severity, the trend across rounds, the tasks
created, and what to run next:

```
run 20261201-121027, round 2: 22 finding(s) in the ledger, 22 new.
open: 0 blocker, 15 major, 7 minor
trend: round 1: 45 findings $51.00 · round 2: 22 findings $47.00

wrote kalfa.findings.json
wrote docs/review/findings-20261201-121027.md
wrote kalfa.plan.json (parentRunId 20261201-121027):
  F2.1: Review findings in crates/tohum-proto (part 1 of 2, 6)
  ...

next:
  kalfa validate
  git add kalfa.findings.json docs/review/findings-20261201-121027.md kalfa.plan.json
  git commit -m "kalfa: follow up review findings of run 20261201-121027"
  kalfa run
```

`followup` never starts a run; you do. A follow-up run starts from your
checkout's last commit, like any run. If the findings are about code that is
still only on `kalfa/<id>`, merge that branch first.

### Rounds, and when to stop

A run's **round** comes from the ledger: it is its parent's round plus 1, and
a run with no parent in the ledger is round 1. A run already in the ledger
keeps the round it was given. The parent is the run's
`parentRunId`, from its state or from the plan it ran. Past
`policy.max_followup_rounds` (default `3`), `followup` refuses, writes nothing
and exits `1`. Instead of a plan it prints every open finding in the ledger as
**residual risk**, with the trend. `--force` does not lift this cap. To go
further, raise the setting.

The **trend** line counts, for each round, every finding recorded in that
round whatever its status is now, and what that round's runs cost. Cost comes
from the run's state, or from its last `run_end` journal event. It is printed
as `$?` when any run's cost is unknown.

A new finding **reopens** an earlier one when that ledger entry is `rejected`,
names the same file, and either its line is within 15 of the new finding's or
the new finding's text cites the entry's ADR number. The new entry is tagged
`reopens: <id>` once, when it is added. Reopened findings stay out of the
area tasks and go into a final task, **"Challenges to earlier decisions"**.
That task re-examines each one and either reverses the decision, with a new
ADR that supersedes the old one, a fix and a regression test, or keeps it.
Matching is mechanical (file, line, ADR number). There is no semantic
deduplication.

### A cost cap for the whole chain

`max_run_cost_usd` caps one run. `policy.max_chain_cost_usd` caps a chain of
follow-up runs: the run itself plus every ancestor reached through
`parentRunId`. When a run starts, it copies `parentRunId` from the plan into
its state. A resume keeps the parent the run started with. Each run's state
is also kept in `.kalfa/runs/<id>/state.json`, which is where ancestors are
read from.

The chain cap is checked everywhere the run cap is: before every attempt and
every review, and between tasks. The check adds this run's spend to the
recorded spend of every readable ancestor. The ancestors' total is read once,
when the run (or a resume) starts. An ancestor with no readable state counts
as $0, gives one warning, and ends the walk, since its own parent is
unknown. Hitting the chain cap stops the run exactly as the run cap does,
with the reason `chain cost ceiling $X reached`. A claude call's
`--max-budget-usd` is the least of what is left under the run, chain and
task caps. When the run has a parent, `kalfa status` prints the chain total
whether or not a cap is set:

```
chain total $98.1234 over 3 run(s), following up 20261201-121027
```

`status --json` adds `chainCostUsd`.

## Autopilot: leaving it overnight

Run `kalfa auto` from the repository root with a committed starting point.
Round 0 runs `kalfa.plan.json` from your current `HEAD` by default. Autopilot
requires `isolation.mode: worktree` with worktrees outside your checkout,
`policy.commit_per_task: true`, and separate run branches. The branch pattern
must include `{run_id}` and defaults to `kalfa/{run_id}`.

After a round finishes, Kalfa considers open findings from all runs in the
chain. If another round is needed, it commits the ledger, findings list and
follow-up plan on the round's branch. The next round starts from that commit,
so the final branch contains the stack. Autopilot follows up the supplied
plan and leaves pushes, pull requests and merges into your branch to you.
Kalfa keeps the plan and code edits in the run worktrees and writes local
run and chain state under `.kalfa/` in your checkout.

### Stop rules

The first applicable rule wins. Blocked tasks in an otherwise finished run
appear in the report, and the chain can still follow up its findings. A
round that left tasks blocked, or skipped behind a blocked one, never
converges: its follow-up round runs them again under their own ids, with the
block reason and where the blocked work is parked added to the task's
details, ahead of any findings tasks.

| Reason | When | Exit code |
|---|---|---:|
| `interrupted` | Ctrl-C, `kalfa stop`, or a run error interrupts the chain. | 130 |
| `provider_unavailable` | A fatal provider error, an exhausted wait, or an exhausted invocation budget stops provider retries. The chain stays resumable. | 1 |
| `run_stopped` | The runner stops early, for example on a run or chain cost ceiling or the consecutive-block limit. | 1 |
| `converged` | The chain has no open findings at or above `fix_severity`, no open blockers carried from tasks landed over review, and its last round left no task blocked or skipped. | 0 |
| `stalled` | A task the follow-up round retried is blocked or skipped again (the report's detail names it). | 0 |
| `max_rounds` | The configured number of follow-up rounds has run. | 0 |
| `stalled` | For `stall_rounds` consecutive rounds, each round left at least as many eligible open findings as the preceding round. | 0 |
| `cost` | The recorded chain spend has reached the effective `autopilot.max_cost_usd` after a round. | 0 |
| `followup_failed` | Kalfa cannot read the findings or ledger, or preparing or committing the follow-up fails. | 1 |

### Configuration

The optional top-level `autopilot` section in `kalfa.yaml` defaults to:

```yaml
autopilot:
  fix_severity: major  # blocker, major, or minor
  max_rounds: 6       # follow-up rounds after round 0
  stall_rounds: 2     # consecutive rounds without a decrease in eligible findings
  max_cost_usd: null  # falls back to policy.max_chain_cost_usd, then no chain cap
```

`autopilot.max_rounds` governs this loop. `policy.max_followup_rounds` governs
standalone `kalfa followup`. Set `max_rounds` to `0` to run only the initial
plan. `kalfa auto --max-rounds <n> --fix-severity <severity> --max-cost <usd>`
overrides those settings for a new chain. The autopilot cost limit is checked
between rounds and spend can exceed it within a round. The runner continues
to enforce the configured task, run and chain ceilings during each round.

### Report and resume

Kalfa prints the path to `.kalfa/auto/<chainId>/REPORT.md` when the invocation
ends. The chain ID is the first run's ID. The report gives the stop reason,
follow-up round count, total cost and final branch, with `git log`, `git diff`
and `git merge` commands. Each round lists its run ID, branch, done and blocked
task counts, findings raised, fixed and rejected, and cost. The report also
lists blocked tasks with their reasons and any parked work, residual findings
by severity (including findings below `fix_severity`), tasks that changed
tests or other protected paths, and, when there are any, tasks that were
[reviewed, not tested](#reviewed-not-tested). If `notify.command` is set, Kalfa sends an
`auto_end` summary as JSON on stdin in addition to the individual run
notifications.

`kalfa status` shows the chain, current round and phase. Use Ctrl-C or
`kalfa stop` to checkpoint an interruption. `kalfa stop` exits 0 only once
autopilot confirms it saved that checkpoint; if the chain ends on its own
first, or the checkpoint cannot be written, it exits 1 without a resume
hint. If the process is killed before
it can write a report, the next resume uses the last saved checkpoint in
`.kalfa/auto/<chainId>.json`. `kalfa auto --resume` continues the latest
unfinished chain using its saved plan and limits. It resumes the interrupted
run or continues a pending follow-up, then returns to the loop.

A chain stopped `provider_unavailable` resumes the same way. The outage stops
the round's run and keeps its worktree, and the chain records
`lastStop: provider_unavailable` instead of ending. The report and exit code
1 are as for any stop. Once the provider is back, `kalfa auto --resume` runs
the round's pending tasks (tasks already `done` are skipped), then its
follow-up, and the loop goes on. `kalfa status` shows the same command. A
chain that an older version ended `provider_unavailable` resumes the same way.

A terminal outcome such as `run_stopped` ends the chain. To finish that
round's tasks anyway, use the `kalfa run --run-id <id>` command shown by
`kalfa status` to resume the round on its own. Pass `--plan <path>` if the
round used a plan other than `kalfa.plan.json` in your checkout. Round 0 uses
the plan `kalfa auto` started with. A follow-up round uses the
`kalfa.plan.json` committed at its starting commit. Do not point `--plan` at
the round's worktree: with `isolation.keep: false` the chain's end can remove
a clean worktree, and `kalfa run` reads the plan before it recreates the
worktree. Copy the plan out of the starting commit instead. `kalfa status
--json` shows it as `baseCommit`:

```sh
git show <baseCommit>:kalfa.plan.json > .kalfa/round-plan.json
kalfa run --run-id <id> --plan .kalfa/round-plan.json
```

Run the redirect in a POSIX shell or `cmd`. Windows PowerShell 5.1 writes
`>` output as UTF-16, which Kalfa cannot parse as JSON.

## Leaving a list of goals overnight

`kalfa auto` follows one plan until its chain stops. `kalfa auto --queue`
works through a list of goals instead: it plans each one itself, runs it as
an autopilot chain, and moves on to the next, without waiting for anyone.

### The queue file

The goals live in `kalfa.queue.json` at the repository root, committed like
the plan:

```json
{
  "version": 1,
  "goals": [
    { "id": "G1", "goal": "Add rate limiting to the webhook dispatcher", "spec": "docs/RATE.md", "status": "pending" },
    { "id": "G2", "goal": "Retry failed webhook deliveries with backoff", "status": "pending" }
  ]
}
```

`id` is `G<n>` and unique. `goal` is the sentence the planner gets. `spec` is
optional: a repository-relative path to a document the planner must follow;
its text goes into the planning prompt and the planner is told to read it.
`status` is `pending`, `running`, `done`, `failed` or `skipped`. A goal that
has run also records `chainId`, `finalBranch`, `endReason`, `costUsd`,
`startedAt` and `finishedAt`, and a failed one its `reason`. The file is
validated against its schema; a malformed file is refused with its path and
the problem, and never rewritten.

The queue commands edit the `kalfa.queue.json` in the current directory.
None of them calls an agent or runs git:

```bash
kalfa queue add "add rate limiting to the webhook dispatcher" --spec docs/RATE.md   # prints G1
kalfa queue add "retry failed webhook deliveries with backoff"                       # prints G2
kalfa queue list                  # id, status, goal, spec, chain, branch, cost
kalfa queue list --json           # the file as JSON
kalfa queue skip G2               # mark a pending goal skipped
kalfa queue remove G2             # remove a pending goal
git add kalfa.queue.json docs/RATE.md && git commit -m "queue"
kalfa auto --queue
```

`queue add` refuses a `--spec` that is not a file under the current
directory. `remove` and `skip` act only on a goal that is still `pending`.
Commit the spec as well as the queue file: the planner reads it from the
branch the goal builds on, and a goal whose spec is not there fails.

### What `kalfa auto --queue` does

1. **A hand-made plan first, if there is one.** When `kalfa.plan.json` holds a
   plan no saved autopilot chain started with, it runs first, as an ordinary
   chain from your `HEAD`. That includes a plan only `kalfa run` has run, and
   the starter plan `kalfa init` writes: remove `kalfa.plan.json` first if it
   should not run. Without one, the queue starts with its first goal. `--plan`
   is not used with `--queue`.
2. **Each pending goal is planned without an interview.** The configured
   planner (`agents.planner`, see *Configuration*) reads the repository in a
   detached planning worktree of the branch the goal builds on, read-only, and
   asks nothing: whatever the goal leaves open becomes the builder's decision
   records. The plan is validated with the same repair retries as
   `kalfa plan`.
3. **The plan is committed** on top of that branch as `kalfa: plan goal <id>`,
   together with the queue file as it stands at that point, and an autopilot
   chain runs it exactly as `kalfa auto` does, starting from that commit.
4. **Goals stack.** Each goal builds on the final branch of the goal started
   before it whose branch still exists (or of the hand-made plan's chain); the
   first builds on your `HEAD`. The last goal's final branch holds everything,
   and the report says so.
5. **Done or failed.** A goal whose chain ends `converged`, `max_rounds`,
   `stalled` or `cost` is `done`, unless the chain's last round left tasks
   blocked or skipped: then the goal is `failed` and the queue ends `blocked`
   (exit `1`) instead of planning the next goal on an incomplete branch. The
   same holds for the hand-made plan's chain. Any other end except `interrupted` and
   `provider_unavailable` makes it `failed`, and so does a plan that is still invalid after the repair
   retries, a plan with a task no configured agent can do, a planner provider
   failure that is not fatal, or a planner that moved `HEAD` in its planning
   worktree. Apart from a chain left blocked,
   a failed goal does not stop the queue: the next goal runs.
6. **What stops the queue.** It ends when no goal is pending, after
   `--max-goals <n>` goals have been started, or when the queue's spend has
   reached `--max-cost <usd>`. With `--queue`, `--max-cost` caps the whole
   queue, and each chain is given what is left of it (or its own cap, if that
   is lower). `--max-rounds` and `--fix-severity` apply to every goal's chain
   this invocation starts; given on the command line they are not saved with
   the queue, so goals started after `--resume` use the `kalfa.yaml` values.
   Those three ends exit `0`.
7. **What pauses it.** A chain that stops `interrupted` (Ctrl-C, `kalfa stop`)
   or `provider_unavailable` leaves its goal `running`, and the resume
   continues that chain. A goal an older version failed for a
   `provider_unavailable` chain is put back to `running` and resumed too. A
   fatal planner provider failure puts the goal back to `pending`.
   Each stops the queue resumably, exiting `130` when interrupted and `1` when
   the provider is unavailable. `kalfa auto --queue --resume` continues it
   where it stopped, with the `--max-goals` and `--max-cost` the queue started
   with. A new `kalfa auto --queue` is refused while a queue is unfinished;
   `kalfa auto --queue --new` starts one anyway and ends the unfinished
   queue `abandoned` (its goals, chains and branches stay as they are, and
   nothing is resumed from it again). A queue another process is still
   running is never abandoned.

`kalfa.yaml` is reloaded before each goal, as before each round. A queue
needs `isolation.dir` outside your checkout, because the planning worktrees
go there.

**The queue file you have checked out is never edited.** The queue reads it
once, when it starts. Progress lives in `.kalfa/queue/<queueId>.json` (the
same atomic writes and resume rules as chain state), and in the copy of
`kalfa.queue.json` committed with each goal's plan on the stacked branches,
which shows the goals as they stood when that goal was planned. So in your
checkout the goals still say `pending` after the queue has run them: take
the final branch, or `kalfa queue skip` them, before you start another queue
from that checkout, or it plans them again.

### Report and status

When the queue ends or stops, Kalfa prints the path to
`.kalfa/queue/<queueId>/REPORT.md`. It has one row per goal (status,
follow-up rounds, cost, end reason), the final branch with the commands to
take it, and a link to each chain's own report. A stopped queue's report says
how to continue it.

While a queue is unfinished, `kalfa status` adds a line

```text
queue <queueId> · goal <id> (<n> of <m>) · <phase>
```

where the phase is `planning`, `running` or `pending`, followed by
`stopped (<reason>), continue with kalfa auto --queue --resume` once it has
stopped. `kalfa status --json` adds a `queue` object. The journal records
`queue_start`, `queue_goal` (with the goal id and the phase: `planning`,
`running`, `done` or `failed`) and `queue_end` (the reason, goals done and
failed, cost and final branch). If `notify.command` is set, it runs once when
the queue ends or stops, with event `queue_end`, whatever `notify.on` lists,
in addition to every chain's `auto_end` and the individual run notifications.

The panel's **Queue** view shows the newest queue: each goal's status, branch
and cost, with a link to its chain report. Its Commands view offers
`queue add` and `auto --queue`, both confirmed; `auto --queue` runs detached,
like `run`, so it outlives the panel.

## The autonomy contract

Every agent gets the same preamble. `kalfa contract` prints it in full; the
part that matters:

> **NEVER ask a question.** No clarifying questions, no confirmations, no
> "would you like me to". Any sentence ending in a question mark is a failure
> of this task.
>
> **On ambiguity:** pick the most conventional option consistent with the
> surrounding codebase, then file an ADR recording what you assumed, why,
> what you rejected, and how expensive it is to reverse. Recording the decision
> IS the approval process.
>
> **Stop only for irreversible actions:** spending money, writing to
> production, deleting data you cannot reconstruct, force-pushing, publishing,
> or a credential you do not have. Ambiguous requirements are NOT blockers.

That last line is the whole design. Every framework that locks you to the
keyboard does so by treating ambiguity as a blocker.

## Safety

What Kalfa can do: create a git worktree for the run, run `isolation.setup`
and your gate commands in it, let the builder edit files in it, commit to a
branch it created, and `git stash`.

What it never does: push, force-push, touch a remote, or delete a stash; and
it never deletes, force-moves or rewrites the run branch (`kalfa/<run-id>`),
any of your branches, or the run's worktree — with two narrow exceptions,
neither of which loses work. With `isolation.keep: false`, a run that ended on
its own has its worktree removed with `git worktree remove`, never forced: git
refuses a tree with uncommitted changes, and then the directory stays. The
branch is kept either way. And when a builder commits its own work in a
sequential run, Kalfa undoes the worker's own commit with `git reset --soft`
straight to the SHA the attempt started from, which returns the run branch to
its pre-attempt tip however many commits the worker made, and puts every byte
of them back in the tree to be gated, reviewed and committed as usual. Apart from those, the run branch only moves forward: by
Kalfa's own commits, by a fast-forward onto a landed lane, or by a revert.
Nothing it does is unrecoverable through git.

Cleaning up after finished runs is a separate step you ask for: `kalfa gc
--yes`, or `isolation.gc.auto: true`. It removes the worktrees of finished
runs with `git worktree remove --force`, but never a run worktree git still
lists that has uncommitted changes, never a branch, and never a run of an unfinished chain or
queue (see *`kalfa gc`*).

The other exception is Kalfa's own scratch. With `policy.parallel` above 1,
each task runs on a lane scratch branch `<run-branch>--<task>` in a lane
worktree under `<run-id>.tasks/`, and those are Kalfa's own, so it forces
things on them. A lane branch is rebased onto the run branch as part of
landing (`git rebase`), and is deleted with `git branch -D`; a lane is cut,
and re-cut, with `git worktree add -B`, which resets the lane branch to the
run branch's tip; a lane worktree is force-removed
(`git worktree remove --force --force`); and the lane branch that keeps a
blocked or interrupted lane's work (`<run-branch>--<task>-blocked` or
`-interrupted`) is set with `git branch -f`. Most cleanup happens after the
lane has landed or been parked on one of those branches, so its work is
committed elsewhere. Two cases discard a lane whose commit was neither landed
nor parked: a retry after a failed landing — a rebase that conflicts with work
that landed meanwhile, where the lane's scratch branch is discarded without its
commit being landed or parked, and the task is redone on the new tip (with
artifacts enabled, the attempt's evidence, including its pre-gate
`diff.patch` and the `landing.conflict.txt`, is kept in the run's artifacts) —
and a resume that discards a lane on purpose and records it in the journal.

- **Your checkout is not the agent's.** By default every run works in its own
  git worktree, outside the repository, on a new branch `kalfa/<run-id>` cut
  from your HEAD. The builder runs with `bypassPermissions` — that copy is
  what it has, not your checkout. Your branch is never switched and your files
  are never written; Kalfa only writes its own `.kalfa/` there.
  It is a separate directory, not a sandbox: an agent with shell access can
  still reach any path your user can. What isolation buys is that nothing
  Kalfa *tells* it to touch is yours.
- **Your uncommitted work is not in the run** — and is left exactly where it
  is. The worktree starts from HEAD, so Kalfa's work can never be mixed up
  with yours; it warns and lists what was left out, because an uncommitted
  `docs/SPEC.md` is one the agents never see.
- **The worktree lives outside the repository**, so your own test runner, type
  checker and linter never discover a second copy of the project.
- **Setup fails before anything is spent.** `isolation.setup` runs once in a
  fresh worktree; a failing command, or one that leaves files git would
  commit, stops the run with its output saved before the first agent starts.
- **`isolation.mode: none`** is the old behaviour: the run cuts its branch in
  your checkout with `git checkout -b`, and **preflight refuses to start** on a
  dirty tree so its work is always distinguishable from yours.

**The builder is held to that mechanically, not only by the contract.** The
contract tells it to stop before irreversible actions; a prompt is a request.
So a claude builder is also started with a `--settings` file whose
`permissions.deny` rules hold even under `bypassPermissions`: `git push`,
`git reset --hard`, `git clean`, `git rebase`, `git filter-branch`,
`git stash drop`/`clear`, `npm`/`pnpm`/`yarn publish` and `rm -rf`. Each git
and publish rule is stated for `PowerShell(...)` as well as `Bash(...)`: on
Windows the CLI offers the builder a PowerShell tool beside Bash, and a
Bash-only list would leave `git push` one tool away. The list is
`policy.deny_commands`; `[]` turns it off. The rules are Claude Code
permission rules and match a command by prefix — a determined enough command
line (a script that pushes, say, or a command-running tool other than those
two) is not a match, so this is a guard rail rather than a sandbox.

A **codex** builder has no equivalent flag. Its `workspace-write` sandbox has
no network access by default, which is what stops a push or a publish there;
`danger-full-access` removes that, and Kalfa cannot put it back.

- **A new branch per run** (`kalfa/<run-id>`), unless you set
  `use_current_branch` (which needs `isolation.mode: none`).
- **One commit per task**, so a failure at task 9 never loses tasks 1–8.
- **Failed work is stashed**, not left in the tree, so the next task does not
  build on a broken base. It is fully recoverable — `git stash list`. The
  stash stack is shared by every worktree of a repository, so `BLOCKED.md`
  names the stash by sha (`git stash apply <sha>`); a bare `git stash pop` in
  your checkout could pick up a blocked task's work instead of your own.
- **`.kalfa/` ignores itself** from within, so run state is never committed to
  your history and never swept up by a stash. It exists only in your checkout;
  nothing creates it in a worktree.
- **A resume continues where the run was.** `--run-id` reuses the run's
  worktree, or recreates it from the branch if you deleted the directory. A
  run started before worktree isolation existed is resumed in place, the way
  it was started.
- **`max_run_cost_usd`** is checked before every attempt and every review,
  not just between tasks, and each claude call is started with
  `--max-budget-usd` set to what is left — so neither a task's retries nor one
  runaway call can spend through it. Hitting it mid-task stops the run the way
  an interruption does: the task's work is stashed, the task is blocked with
  the reason, and `stoppedEarly` says which ceiling. `max_task_cost_usd` does
  the same for one task and lets the run carry on. A reviewed task keeps
  `review_budget_share` of `max_task_cost_usd` (default 0.2) for its review:
  the builder's `--max-budget-usd` (and codex's estimated-cost kill) is what
  is left of the task ceiling minus that reserve, and the review is given at
  least the reserve even when the builder overshot. A review that still
  cannot run for budget (a run or chain ceiling, or the review stopped at its
  own budget) does not cost work whose gates ran and passed: the task lands,
  its attempt records `stoppedBy: review_budget` and the journal a
  `review_unaffordable` event saying it landed unreviewed. `max_chain_cost_usd` is
  checked at the same points against this run's spend plus its follow-up
  ancestors', and stops the run the same way.
- **An interrupted run is not silently repeated.** `kalfa run` refuses to
  start a new run while an earlier one never finished, and tells you the id to
  resume — starting over would redo work you have already paid for. Resuming
  is also allowed to find a dirty tree, because that dirt is the interrupted
  task's own half-finished work — in the worktree, or in place for
  `isolation.mode: none`.
- **One run at a time per repository.** A lock file records the pid; a second
  run refuses to start rather than interleaving commits and clobbering state
  with the first. A lock whose process is gone is treated as stale and taken
  over, so a crash never blocks the next run.

## Configuration

See `kalfa.yaml` from `kalfa init`. The parts worth thinking about:

```yaml
policy:
  max_attempts: 3             # per task, including the first
  blocking_severity: major    # which review findings force a retry
  on_review_churn: block      # block or land when green attempts exhaust retries on new findings
  verify_review_claims: true  # check a finding against the diff before it may block
  abort_after_consecutive_blocks: 3
  provider_wait_minutes: 180 # per agent invocation, starting at its first transient error
  # max_run_cost_usd: 25.0    # whole run; checked before every attempt and review
  # max_task_cost_usd: 5.0    # one task, all attempts; blocks that task, run continues
  # review_budget_share: 0.2  # 0-0.9 of max_task_cost_usd kept for a reviewed task's review
  # max_chain_cost_usd: 100.0 # this run plus its follow-up ancestors; stops the run
  max_followup_rounds: 3      # rounds `kalfa followup` will plan; past it, residual risk
  followup_max_findings_per_task: 6 # target for split area tasks
  deny_commands:              # denied to a claude builder even under bypassPermissions
    - "Bash(git push:*)"      # ...the full default list is in `kalfa init`'s kalfa.yaml
                              # [] turns it off
  replan: true                # revise the remaining plan when a task blocks
  max_replans: 2              # planner consultations per run, failed ones included
  parallel: 1                 # independent tasks at once; 2–3 is a good start.
                              # >1 needs isolation.mode: worktree and commit_per_task
  gate_slots: 1               # with parallel >1: lanes that may run heavy gates at once
  machine_gate_slots: 1       # at any parallel: heavy gates at once across every Kalfa
                              # process of this user on this machine; 0 turns it off
  # min_free_memory_mb: 4096  # hold new lanes and heavy gates below it
                              # default: 25% of physical memory
  max_cpu_busy: 0.9           # CPU busy fraction (0-1] counted as saturated
  gate_load_wait_max_ms: 300000 # at parallel 1: the longest a heavy gate waits for
                              # the machine before it starts under load; 0 = no wait
  web: false                  # true allows research tasks, whose researcher reads the web
  # web_allow: ["*.go.dev"]   # host globs; default: none, which is no limit
  # web_deny: ["*.example"]   # host globs; default: none
  web_snapshot_max_mb: 10     # source snapshots kept per research task, in MB

agents:
  # builder: ... reviewer: ...
  # planner:                  # optional; plan, spec, replanning and the queue
  #   provider: claude        # default: read-only claude, 40 turns, 15 minutes
  #   model: opus             # always read-only: write tools denied and acceptEdits
  #                           # (claude), sandbox read-only (codex)
  # artist: ...               # optional; claude, codex or your own command
  # researcher: ...           # optional; the only agent meant to read the web,
                              # and only with policy.web: true
```

`policy.on_review_churn` defaults to `block`, which parks the work when
review keeps blocking through the last attempt. With `land`, the last attempt
can land as `done` after two or more attempts if every attempt passed its gates
and every review blocked only on new findings. Dependents can then run. A
failed gate or a repeated blocking finding keeps the normal retry and block
behavior. `TASKS.md` marks the task as `landed over review` and lists the
unresolved blockers and their evidence. Follow-up carries blocking findings
from every attempt with their original severity. Autopilot counts those
findings at any `fix_severity`, subject to its round, stall and cost limits.

### The builder's MCP servers

A claude builder loads none of your MCP servers: when `agents.builder` is
claude and does not set `strict_mcp_config`, it defaults to `true` and the
builder runs with `--strict-mcp-config`, as the claude reviewer does. A
builder that needs an MCP server says so with `strict_mcp_config: false`; an
explicit value is always kept. Codex builders are unaffected. The builder's
tools are not narrowed: only MCP servers are left out.

### The planner: `agents.planner`

One planner does all the planning: `kalfa plan`, `kalfa spec`, replanning
after a block, and planning each goal of `kalfa auto --queue`. The optional
`agents.planner` in `kalfa.yaml` chooses it, with the same schema as
`agents.builder` and `agents.reviewer`.

Without it, the planner is the default: claude, read-only, at most 40 turns
and 15 minutes per call. `kalfa plan --model <model>` and
`kalfa spec --model <model>` still set its model. Replanning uses the
builder's model when the builder is claude.

With it, the agent you configure is used with its own limits, and `--model`
still replaces its model. It stays read-only whatever the file says: a claude
planner runs with `permission_mode: acceptEdits` and with `Edit`, `Write`,
`NotebookEdit` and `MultiEdit` added to its `disallowed_tools`, and a codex
planner always runs with `sandbox: read-only`. Both get the same prompts, and
the plan is validated and repaired the same way.

A provider failure from the planner (an expired login, a
missing CLI) is reported as `planner unavailable: <provider>: <message>`, not as a
plan that failed validation, and is not retried as one. `kalfa doctor` prints
a `planner` line with the provider and model, and checks that the planner's
CLI is on `PATH`, which is claude when `agents.planner` is not set.

### What an agent can do: `capabilities`

Any agent may list what it can do, from `see` (look at an image file), `web`
(search and fetch pages) and `image_gen` (write an image file):

```yaml
agents:
  reviewer: { provider: codex, capabilities: [see] }
```

Leaving the key out means whatever Kalfa detects. An empty list, `[]`, means
none of them.

Kalfa asks the installed CLIs what they can do:

| | `see` | `web` | `image_gen` |
|---|---|---|---|
| claude | has the tool `Read` | has the tools `WebSearch` and `WebFetch` | never |
| codex | `codex exec` takes `--image`, or the feature `view_image` is on | `codex exec` or `codex` itself takes `--search` | the feature `image_generation` is on, and `sandbox` is not `read-only` |
| command | declared | declared | declared |

- A claude agent has a tool when `tools` lists it (or is not set) and
  `disallowed_tools` does not name it. A rule for some of a tool's uses, such as
  `WebFetch(domain:example.com)`, does not count as taking it away.
- `codex features list` shows which codex features are on. The flags are looked
  for in `codex exec --help`, and `--search` then in `codex --help`.
- `web` on a codex agent says what its CLI can do. Kalfa turns the search on for
  the researcher of a `research` task only, never for a builder or a reviewer.
- A CLI that is missing, fails, takes more than 10 seconds or prints something
  Kalfa cannot read can do nothing.
- `capabilities` can only take away. Naming one that was not detected does not
  make it available. Only a `command` agent is taken at its word, because
  nothing can be detected about it.

`kalfa doctor` prints one line per agent under `capabilities`, each capability
with how it was established: `probed`, `declared` or `not available`. A missing
one is information, not a failure; when `capabilities` asks for it by name,
doctor also says why it is missing.

### Who makes and who reviews a product

A task whose `kind` is not `build` names no agent. Kalfa picks one to make the
product and one to review it, and `kalfa validate` prints both.

| `kind` | Made by | The reviewer needs |
|---|---|---|
| `document` | the builder | |
| `design` | the builder | `see` |
| `research` | `agents.researcher`, which needs `web`, and only with `policy.web: true` | |
| `asset` | the first with `image_gen` of `agents.artist`, the builder and the reviewer's vendor | `see` |

- **An `asset` task always needs `image_gen` in this version**, whatever type of
  file it asks for, an SVG included.
- The *reviewer's vendor* is a copy of a codex reviewer that may write
  (`sandbox: workspace-write`), used when its CLI generates images. Your
  reviewer itself stays as configured, and its `capabilities` apply to the copy:
  `[see]` keeps it from making images.
- **Every such task needs `agents.reviewer`**, even with `policy.review: false`:
  the review against its criteria is its only check.
- The review goes to your reviewer, or to the builder in a read-only form when
  your reviewer is the same provider and model as the maker. For `asset` and
  `design` an agent that cannot see images is passed over, even if that leaves
  the maker's own model to review; `kalfa validate` then says it is a weaker
  review. A `command` agent never reviews.

The CLIs are asked at `kalfa validate` and at the start of `kalfa run`,
`kalfa auto` and `kalfa auto --queue`, new or resumed, and only when the plan has
such a task. `kalfa validate` adds a line for each:

```
  T7 (asset): made by reviewer-vendor (codex), reviewed by builder (claude)
```

When a task has nobody, `validate` prints every problem and exits `1`, and a run
is refused before it is created:

```
kalfa: the configured agents cannot carry out this plan:
  T3 (asset) needs image_gen, which no configured agent has; run kalfa doctor to see what each agent can do
```

| The error says | What to do |
|---|---|
| `policy.web is off` | set `policy.web: true`, if research tasks may read the web |
| any other `needs web` | configure `agents.researcher`: claude with `WebSearch` and `WebFetch`, or a codex whose CLI takes `--search` |
| `needs image_gen` | configure `agents.artist`, or turn on `image_generation` in codex |
| `reviewer cannot see images` | give the reviewer or the builder `see` |
| `no reviewer is configured` | configure `agents.reviewer` |

In a queue, a goal whose generated plan has such a task fails with that reason
and the next goal runs.

### The artist: `agents.artist`

The optional `agents.artist` makes images. With provider `claude` or `codex`
it takes the same keys as the builder, with the same defaults. With provider
`command` it is any program of your own, such as a local image generator:

```yaml
agents:
  artist:
    provider: command
    model: sdxl               # optional; only names the agent, as command:sdxl
    command: python tools/generate.py --prompt-file {prompt_file} --out {output_dir} --width {width} --height {height}
    capabilities: [image_gen] # required: Kalfa cannot detect it
    timeout_ms: 600000        # default: 30 minutes
```

| Placeholder | Becomes |
|---|---|
| `{prompt_file}` | the path of a UTF-8 text file with the prompt; required |
| `{output_dir}` | the directory to write the files to, which exists; required |
| `{width}`, `{height}` | the size asked for, in pixels |

- For an `output` that is a file, `{output_dir}` is the directory it is in, and
  the command has to give the file its name. An `output` without an extension is
  taken for a directory; end it in `/` to be clear.
- **Do not put quotes around the placeholders.** Kalfa quotes the paths itself
  for the shell in use, spaces included; quotes of your own would undo that.
  `{output_dir}/icon.png` works as it stands.
- `command` is a single line. Any other `{name}` is an error, but `${NAME}` is
  left to the shell.
- The command runs like a gate: under `cmd.exe` on Windows and `/bin/sh`
  elsewhere, in the task's directory, with nothing on its standard input. The
  prompt is only ever in the file, which is deleted when the command ends.
- Exit code 0 is success. Anything else fails with the exit code and the end of
  the command's stderr. Past `timeout_ms`, or on Ctrl-C, it is killed with
  every process it started.
- It runs with your user's rights. `sandbox`, `permission_mode`, the tool lists
  and `policy.deny_commands` do not apply to it.
- **Cost ceilings cannot count what a command agent spends.** Its cost is
  always reported as unknown (`+`), so if it calls a paid service, set a limit
  there.

Only `agents.artist` accepts provider `command`.

### The researcher: `agents.researcher`

The optional `agents.researcher` is the agent for reading the web, provider
`claude` or `codex`. Kalfa never adds one by itself. Web pages are untrusted
input, so its defaults keep it away from your code and your shell:

- **claude**: the builder's `model` when the builder is claude too,
  `permission_mode: dontAsk`, `strict_mcp_config: true`, and the tools
  `WebSearch`, `WebFetch`, `Read`, `Grep`, `Glob`, `Write` and `Edit`, the last
  two only under `docs/research/`. `Bash` and `PowerShell` are denied.
- **codex**: `sandbox: read-only`, and web search turned on with `--search`. It
  cannot write files, so its final message is the document: Kalfa writes it to the
  task's `output`, without the code fence if the whole message is in one marked
  `markdown`, `md` or nothing. That is so with any `sandbox` you set. When only
  `codex --help` lists the flag, as in codex-cli 0.172.0, Kalfa puts it before
  `exec` and adds `-c web_search=live`. That a flag there reaches `codex exec` has
  not been verified.

A key you set replaces that default only. Under `dontAsk` a tool runs only when
`allowed_tools` lists it, so a tool you add to `tools` has to be added there
too. To limit where it writes, use an `Edit(<path>/**)` rule: Claude Code applies
it to every tool that writes files, and ignores a path on `Write`.

**The web is off by default.** Kalfa starts the researcher only with
`policy.web: true`. Without it `kalfa validate`, `kalfa run` and `kalfa auto`
refuse a plan with a `research` task, even when a researcher is configured, and
a queue goal with such a plan fails.

```yaml
policy:
  web: true
  web_allow: ["go.dev", "*.python.org"]
  web_deny: ["ads.python.org"]
  web_snapshot_max_mb: 10
```

| Key | Default | Meaning |
|---|---|---|
| `web` | `false` | whether research tasks may run |
| `web_allow` | none | host globs research is limited to; none, or `[]`, is no limit |
| `web_deny` | none | host globs research must not read |
| `web_snapshot_max_mb` | `10` | the most that the source snapshots of one task may take, a positive integer in MB of 1024*1024 bytes |

- An entry of the two lists is a host name that may contain `*`: ASCII letters,
  digits, `.`, `-`, `_` and `*`. A scheme, a port, a path or a space is a config
  error. Quote an entry that starts with `*`, which YAML reads as an alias.
- **A claude researcher gets the two lists as `WebFetch` rules.** With
  `web_allow` set, each rule in `allowed_tools` that allows all of `WebFetch`
  (`WebFetch`, `WebFetch(*)`, `WebFetch(**)` or `WebFetch(domain:*)`) is replaced
  by one `WebFetch(domain:<glob>)` per entry. A narrower rule of your own, such as
  `WebFetch(domain:docs.python.org)`, is kept, and none is added when
  `allowed_tools` has no `WebFetch`. Each `web_deny` entry is added to
  `disallowed_tools` as `WebFetch(domain:<glob>)`. Globs are passed on as you
  wrote them; whether the claude CLI understands a `*` inside a domain rule has
  not been verified. `WebSearch` is not limited.
- **A codex researcher only gets the two lists in its prompt**, as the hosts it may
  and may not cite. codex has no equivalent of the `WebFetch` rules, so nothing
  keeps it from reading other pages.
- **The allow list limits a researcher only under `permission_mode: dontAsk`**,
  its default: `allowed_tools` says what runs without asking, and `dontAsk` is what
  refuses everything else.
- **These rules are not the enforcement.** They keep the researcher from wasting
  effort on pages that will not count. The enforcement Kalfa vouches for is its
  own fetch of each cited source, which applies the same two lists to the first
  address and to every redirect. See the citations gate under
  [How a non-build task runs](#how-a-non-build-task-runs).
- `policy.web` is about the researcher only. While it is off Kalfa adds no web
  tool to any agent, but it does not take away one that the builder, the
  reviewer or the planner has from its own CLI or your configuration: they run
  exactly as they would without the key. To keep the web from one of them, put
  `WebSearch` and `WebFetch` in its `disallowed_tools`.

### Provider failures

Kalfa recognizes provider failures from Claude and Codex CLI diagnostics.
Authentication failures, invalid credentials and a missing CLI stop the run
immediately. Transient errors such as rate or usage limits, overload, HTTP
429 or 5xx responses, and network failures retry the same call within the
same task attempt. The waits are 1, 2, 5 and 10 minutes, then 15 minutes
between retries. A recognized future reset time takes precedence within the
same wait budget. `policy.provider_wait_minutes` defaults to `180` per
invocation, starting at its first transient failure. Set it to `0` to stop
on the first transient failure.

Waiting costs nothing. Any cost the failed call reports counts toward spend
and reduces the invocation's remaining budget. If that budget is exhausted,
Kalfa stops immediately with `provider unavailable`, even when time remains
in the wait window. The same stop applies when the wait runs out or the
error is fatal. Provider failures consume neither a task attempt nor a block
and contribute nothing to `abort_after_consecutive_blocks`. Paused tasks
stay pending for resume. In parallel runs, already issued calls may finish.

Kalfa prints and journals `provider_wait` and `provider_unavailable` events.
The stop reason is `provider unavailable: <provider>: <first line of the message>`.
When that first line would be a log line from `rmcp`, the MCP client inside
Codex, Kalfa uses Codex's own last `ERROR` line instead, or `codex exited
<code>` when there is none. The attempt's `builder.stderr.log` keeps the full
stderr.
`kalfa status` shows the reason and the run's resume command. The run exits
with code `1` and sends a `failed` notification if configured for that event.

### Cost ceilings and estimates

Every figure Kalfa prints says what kind of number it is:

| Shown | Means |
|---|---|
| `$1.2345` | every agent reported what it charged (claude does) |
| `~$1.2345` | part of it is an **estimate**: codex reports tokens, not dollars, and Kalfa priced them |
| `$1.2345+` | part of it is **unknown**: an agent reported nothing usable, so the total is a floor |

Codex is run with `--json`, and the token usage in its `turn.completed` events
is multiplied by a price table. Kalfa ships estimates for the common codex
models; they are list prices as Kalfa last knew them, they will drift, and
they know nothing of your plan or discounts. Override or extend them:

```yaml
pricing:
  codex:                      # no `model:` set — the CLI's default model
    input_per_mtok: 1.25
    cached_input_per_mtok: 0.125
    output_per_mtok: 10
  gpt-5-mini:                 # an agent with `model: gpt-5-mini`
    input_per_mtok: 0.25
    output_per_mtok: 2
```

A model with no price row is reported as unknown (`+`) rather than priced at
some other model's rate.

The ceilings use these figures, so a ceiling over estimated spend is enforced
against an estimate. Claude calls get `--max-budget-usd` set to the smaller of
what is left of the run and of the task; a codex call is killed once its
running estimate passes the same figure.

Gates run in declaration order and the first required failure stops the rest —
a type error makes test output noise, and the worker is better served by one
real error than a cascade. Mark slow or flaky checks `required: false` to have
them reported without forcing a retry. A gate that runs past its `timeout_ms`,
or is interrupted by Ctrl-C, has its whole process tree killed — the shell and
every process it started — so a command that never exits, such as a test runner
in watch mode, fails the gate instead of hanging the run.

A gate is **heavy** unless it says `heavy: false`. In a run with
`policy.parallel` above 1, a heavy gate takes one of `policy.gate_slots` slots
(see [Gate slots and CPU share](#gate-slots-and-cpu-share)); mark a check that
is quick and light, such as a linter on the changed files, `heavy: false` to let
it run whenever its lane is ready.

A gate that produces files, such as screenshots, can name them in `outputs`, a
list of globs relative to the worktree. Kalfa copies the matching files into the
attempt's artifacts, under `gates/<name>/outputs/` with their relative path,
whether the gate passed or failed:

```yaml
gates:
  - name: screens
    run: node scripts/screenshots.mjs     # your own script, for example with Playwright
    outputs: [".kalfa-shots/**/*.png"]
    max_output_files: 50                  # the default
    max_output_mb: 20                     # the default, for all the gate's files together
```

- **Matching files are deleted from the worktree after the copy**, unless they
  are committed in `HEAD`, so that they are not committed with the task. This
  includes files that were there before the gate ran, and happens with
  artifacts turned off too, when nothing is copied. A glob must therefore name
  only build products, best in a directory of their own. A committed file that
  matches is left in place, and is copied only when the gate changed it.
- **Matching ignores case**, on every platform.
- **Files over a cap are skipped**, not copied, and listed as `skippedOutputs`
  in the gate's result in `state.json` and the journal. They are deleted from
  the worktree like the others.
- **A gate that passes but produced nothing fails** with
  `declared outputs missing: <globs>`, which goes back to the builder. A file
  the gate did not write or change does not count as produced.
- **The builder is asked to look at the images itself.** When a glob of one of
  the task's gates ends in an image extension (png, jpg, jpeg, gif or webp), the
  builder's prompt says how to run that gate's command, and its `serve` command
  on a port that is free for the attempt, and asks it to open the images and fix
  what looks wrong before it finishes. What it leaves that matches any of such a
  gate's `outputs` is deleted before its work is checked, except files committed
  in `HEAD` and files under the `output` of a task that makes a product. An
  agent with provider `command` is not asked.

**The reviewer looks at the images among them.** When the gates of a `build` task
leave png, jpg, jpeg, gif or webp files, the reviewer (and the second opinion)
gets that attempt's images along with the diff, each named with its gate and its
page (the file name without its extension). It is told to check the task's
`acceptance` against what is on screen, and to report what is visibly broken even
when no criterion names it. A codex reviewer gets at most the first 10 attached.
This needs observability artifacts on, and a reviewer that can open images
(`kalfa doctor` says whether it can). With one that cannot, the work is still
reviewed from the diff, and the attempt says so in the run log and the journal
(`agent_note`): `the reviewer could not see the screenshots: <why>`. A finding
about a screenshot cites its path under `.kalfa/runs/`.

A gate that needs the app running can say how to start it in `serve`. Kalfa
starts the server, waits until it answers, runs the gate's `run`, and stops the
server:

```yaml
gates:
  - name: smoke
    serve:
      run: npm run dev -- --host 127.0.0.1 --port {port}
      ready_url: http://127.0.0.1:{port}/
      ready_timeout_ms: 120000            # the default
    run: npm run check:site -- http://127.0.0.1:{port}/   # your own check command
```

- **`run`** starts the server and must stay in the foreground: a command that
  exits before the server answered fails the gate.
- **`ready_url`** is requested until it answers with a status below 500, for at
  most `ready_timeout_ms`.
- **`{port}` is a free port Kalfa picks for each run of the gate**, so parallel
  tasks do not collide. It is replaced in `serve.run`, `serve.ready_url` and the
  gate's own `run`, and only for a gate with `serve`; elsewhere `{port}` stays as
  written. `PORT` and `KALFA_PORT` hold the same number in the environment of
  both processes.
- **Waiting for the server does not count against the gate's `timeout_ms`**,
  which starts with the gate's own command.
- **The server is killed with the gate**, however the gate ends, along with
  every process it started.
- **A server that never answers fails the gate** with `server never became
  ready` and the last 50 lines of its output, which goes back to the builder.
  All of its output is kept as `gates/<name>/serve.log` in the attempt's
  artifacts.

Bind the server to `127.0.0.1`, as above: many dev servers can listen on every
interface, which would open the unfinished app to your network.

[Screenshots with `kalfa snap`](#screenshots-with-kalfa-snap) has a screenshot gate
built this way.

```yaml
observability:
  artifacts: true             # per-attempt transcripts, gate output, diffs, findings
  capture_prompts: false      # prompts embed repo content; opt in
  redact_patterns: []         # extra regexes masked out of everything written

notify:
  command: null               # one shell command; run summary as JSON on stdin
  on: [completed, blocked, failed]
  timeout_ms: 30000

isolation:
  mode: worktree              # worktree | none (none = work in your checkout, the old way)
  dir: null                   # worktree root; default ../.kalfa-worktrees/<repo-name>
  setup: ["npm ci"]           # run once in a fresh worktree, before the first task
  setup_timeout_ms: 1800000   # per setup command
  keep: true                  # keep the worktree after the run; the branch is always kept
  # gc:                       # optional; defaults for `kalfa gc` (its flags win)
  #   keep: 3                 # keep the newest n finished runs
  #   older_than_days: 14     # only runs finished longer ago than this
  #   artifacts: false        # also remove .kalfa/runs/<id>/artifacts/
  #   auto: false             # true: collect with --yes semantics when an autopilot
  #                           # chain or queue ends (not when interrupted or stopped);
  #                           # a gc failure is a warning
```

`kalfa init` fills `setup` from the lockfile it finds: `package-lock.json` →
`npm ci`, `pnpm-lock.yaml` → `pnpm install --frozen-lockfile`, `yarn.lock` →
`yarn install --frozen-lockfile`, `bun.lockb` → `bun install`. A worktree is a
bare checkout — no `node_modules`, nothing git ignores — so without it every
gate that needs dependencies fails, on every attempt of every task. `kalfa
doctor` and `kalfa run` both warn when a lockfile has no setup to go with it.

`kalfa init` also looks for a web frontend: a `package.json` that depends on
`next`, `react-scripts` or `vite`, or else a `wails.json`, whose frontend is in
its `frontend:dir` (default `frontend`). When it finds one, it adds a screenshot
gate named `screens` to the end of `gates`, commented out:

```yaml
  # - name: screens
  #   serve:
  #     run: "npm run dev -- --host 127.0.0.1 --port {port} --strictPort"
  #     ready_url: "http://127.0.0.1:{port}/"
  #   run: "kalfa snap http://127.0.0.1:{port}/ --out .kalfa-shots/index.png"
  #   outputs: [".kalfa-shots/*.png"]
```

Remove the first `# ` from each of its lines to turn it on; the explanation above
it is commented twice and stays a comment. The script is the first of `dev`,
`start` and `serve` that runs the tool, else the first that exists. If there is
none, the gate says so and its `serve.run` has to be corrected. The package
manager comes from the lockfile beside the frontend, then the one in the root,
else it is npm. `react-scripts` has no port options: it reads `PORT`, which Kalfa
sets, and needs `BROWSER=none` and `HOST=127.0.0.1` in its `.env`. Without a
frontend nothing is added. `setup` is filled from a lockfile in the root only, so
a frontend with its own lockfile in a subdirectory needs its install command
added there. See [Screenshots with `kalfa snap`](#screenshots-with-kalfa-snap).

Setup runs again on resume only if the worktree had to be recreated, or the
last setup never finished. Its output is kept under
`.kalfa/runs/<run-id>/setup/`.

### Screenshots with `kalfa snap`

`kalfa snap <url>` takes a screenshot of a page with a browser that is already
on the machine, so a project without Playwright can still have a screenshot
gate:

```yaml
gates:
  - name: screens
    serve:
      run: npm run dev -- --host 127.0.0.1 --port {port}
      ready_url: http://127.0.0.1:{port}/
    run: >-
      kalfa snap http://127.0.0.1:{port}/review --out .kalfa-shots/review.png &&
      kalfa snap http://127.0.0.1:{port}/graph --out .kalfa-shots/graph.png
    outputs: [".kalfa-shots/*.png"]
```

It needs no git repository and no `kalfa.yaml`. The URL is an `http`, `https` or
`file` URL. On success it prints `wrote <file>` and exits 0; on any failure it
prints the reason to stderr and exits 1. An image already at that path is
removed before the page is requested, so a page that fails leaves none there.

| Option | What it does |
|---|---|
| `--out <file>` | The file to write, relative to the working directory. It must end in `.png`, and one that exists is replaced. Default `.kalfa-shots/<name>.png`, where the name is the URL's path with everything but ASCII letters, digits, `.`, `_` and `-` turned into `-`: `/docs/intro` gives `docs-intro.png`, and `/` gives `index.png`. The query is not part of it, so give pages that differ only there an `--out` each |
| `--size <WxH>` | The window's size in pixels, each side from 1 to 10000. Default `1280x800`. The picture is of the window, not of the whole length of the page |
| `--wait-ms <n>` | How much time the page's timers get before the picture, from 0 to 600000. Default 0: as soon as the page has loaded. Raise it for a page that draws itself after loading |

**The browser** is the first of Chrome, Edge, Chromium and Brave that is found,
each on `PATH` first and then in its usual install place on Windows and macOS.
It runs headless with an empty profile of its own, so it has none of your
logins and does not touch a browser you have open.

**`KALFA_BROWSER`** names another one, as a path or a command on `PATH`. One that
does not exist is an error, not a reason to look further. It can also be a
wrapper script that adds flags. A Chromium browser refuses to run as root with
its sandbox on, for example, which is the usual case in a container:

```sh
#!/bin/sh
exec chromium --no-sandbox "$@"
```

On Windows a `.cmd` or `.bat` wrapper works only while the URL and the paths have
none of `" % ^ & | < >` in them; the shot is refused otherwise.

**A page counts as not loaded**, and no browser is started, when:

- its server cannot be reached, or does not answer within 30 seconds;
- it answers with a status of 400 or above, after redirects;
- its certificate is not valid, such as a self-signed one;
- a `file` URL names no file, or a directory.

The page is requested once for this check, without a proxy, and then again by
the browser. An error in the page's own scripts is not noticed: that is what
looking at the picture is for. A browser that exits with an error, writes no
image, or takes longer than 60 seconds plus `--wait-ms` fails the command too,
with what the browser printed to stderr.

## Running tasks in parallel

By default a run takes one task at a time and its wall-clock is the sum of the
plan. `policy.parallel: N` runs up to N tasks at once. `kalfa validate` and
`kalfa run --dry-run` print the plan in **waves** — wave 1 has no dependencies,
wave 2 depends only on wave 1, and so on — which is how much parallelism your
dependency graph actually allows. The real schedule is greedy: a task starts the
moment its last dependency has landed and a lane is free, in topological order.

**Each running task gets its own worktree**, on a scratch branch
`<run-branch>--<task>` cut from the run branch's tip at the moment it starts,
under `<run-id>.tasks/` beside the run's worktree — never inside it, and never
inside your checkout. Builder, gates, reviewer, the diff the reviewer is shown
and the ADR index refresh all happen there. (`--` rather than `/`: git cannot
have a branch `kalfa/<run-id>` and a branch `kalfa/<run-id>/T1` at once.)

**`isolation.setup` runs in every task's worktree**, every time one is cut.
Copying or linking `node_modules` from the run worktree would share mutable
state between tasks running at once, so it is not done: with `npm ci` as setup
and `parallel: 3`, expect three installs at the start and one more for every
retry that follows a failed landing. Its output is under the attempt's
`setup/` artifact directory.

### Landing

A task that passes its gates and review is **landed**, one landing at a time:

1. Kalfa's own files (TASKS.md, BLOCKED.md, the ADR index) are taken out of the
   task's work — they are written only on the run branch — and the task is
   committed in its worktree: one commit, the same message as always.
2. That commit is **rebased onto the run branch's current tip**. If it does not
   apply cleanly, the rebase is aborted and the attempt fails with *"your change
   conflicts with T1, T4 that landed while you worked; here is the conflict"*,
   the conflicting files and the markers. The task is retried in a **fresh
   worktree cut from the new tip**; it counts toward `max_attempts`.
3. The run branch is **fast-forwarded** to the rebased commit. History stays
   linear, one commit per task, no merge commits.
4. If any other task landed since this one's worktree was cut, its **required
   gates run again in the run worktree** — each change passed on its own, the
   combination never ran. If they fail, the landing is undone with
   **`git revert`** (never a reset: the run branch is only ever added to), and
   the attempt fails with the gate output and the names of the tasks it landed
   on top of. Retried from the new tip, like a conflict. A task that landed with
   nothing new under it — a plain fast-forward — skips this; its gates already
   ran on exactly that tree.

Kalfa's bookkeeping commits on the run branch do not count as "something
landed": only task commits and reverts do.

**Decision records cannot collide.** Two lanes cut from the same tip are both
told "your next ADR is 0007". At landing, a lane's new records are checked
against the run branch; if any number is taken, all of them are renumbered from
the next free one — filename, heading, and the lane's own references to the old
number — before the rebase, so `0007-x.md` written by two tasks is neither an
add/add conflict nor two records with one number. References to the old numbers
in every text file the lane added or modified are rewritten too: `ADR 0007`,
`ADR-0007`, `adr/0007-…` and markdown links to `0007-<slug>.md` — never a bare
four-digit number in code. The journal records each renumbering
(`adrs_renumbered`, with the task id, the `{from, to}` file-name pairs and the
files rewritten), and the attempt's `decision.json` carries the same pairs as
`adrsRenumbered`. `applyAdrRenumbering` in `src/adr/adr.ts` applies such a map
to any other text that cites the old numbers.

### Blocks, replans and the consecutive-block stop

- **A blocked task's work goes to a branch, not the stash.** There is no shared
  tree to keep clean, so the abandoned work is committed onto
  `<run-branch>--<task>-blocked`, and BLOCKED.md and TASKS.md say so, with the
  `git log -p` and `git cherry-pick` to read and recover it. One at a time
  (`parallel: 1`) still stashes, as before.
- **Replanning sees a still world.** Completions are handled one at a time;
  nothing new starts and nothing lands while the planner works. Tasks already
  running are shown to it as *running now*: it may not change them, but unlike
  blocked ones it **may** make a remaining task depend on them — they may yet
  land. Their lanes carry on untouched.
- **`abort_after_consecutive_blocks` counts in completion order.** A task that
  lands resets the count; a block adds one, whichever lane it came from. When it
  trips, nothing new is started and the tasks already running are allowed to
  finish — they have been paid for.
- **Dependents of a blocked task are skipped** after the replan has had its say,
  exactly as one at a time.

### Gate slots and CPU share

N lanes running N full test suites at once, each sized to the whole machine,
can take a workstation down. So in a run with `policy.parallel` above 1:

- **Heavy gates take a slot.** A lane runs a heavy gate only while it holds one
  of the repository's `policy.gate_slots` slots (an integer, at least 1;
  default 1). The other lanes wait. The wait is journalled (`gate_slot_wait`,
  then `gate_slot_acquired` with `waitedMs`), printed by `kalfa status --watch`,
  and listed by `kalfa status` while the run is live. It is **not** counted
  against the gate's `timeout_ms` or in its duration: the clock starts when the
  gate does. Each gate takes its slot for as long as it runs and gives it back
  before the next. Gates with `heavy: false` take no slot.
- **Gates and agents get a CPU share.** Their environment has
  `KALFA_LANES=<parallel>` and, only where Kalfa's own environment does not
  already set them, `GOMAXPROCS`, `GOFLAGS=-p=<n>` and `VITEST_MAX_WORKERS`,
  where n = max(1, logical CPUs / parallel). A `GOFLAGS` without `-p` gets
  ` -p=<n>` appended; one that has `-p` is left alone.

- **Builders run only targeted tests.** The builder's task prompt (and every
  retry prompt) gains a `## Running tests in a parallel run` section: run only
  the tests of what you changed, do not run the full test suite or start test
  runs in the background; Kalfa runs the full verification commands after you
  finish. The gates still run the whole suite, in their slot.

With `parallel: 1` none of this applies: no run slot, nothing added to the
environment, and the builder prompt is unchanged. The machine-wide slot below
still does.

### Machine-wide gate slots

Two Kalfa runs in two repositories know nothing of each other's lanes, so each
could run its full test suite at the same moment. So every heavy gate of every
run, at any `policy.parallel` including 1, also takes one of
`policy.machine_gate_slots` slots (an integer, at least 0; default 1; 0 turns
them off) shared by every Kalfa process of your user on this machine:

- **The slots are OS file locks** on `slot-<i>.lock` in
  `<user cache dir>/kalfa/gate-slots` (`%LocalAppData%\kalfa\gate-slots` on
  Windows, `~/.cache/kalfa/gate-slots` on Linux, `~/Library/Caches/kalfa/gate-slots`
  on macOS; `KALFA_GATE_SLOT_DIR` overrides it). `LockFileEx` on Windows,
  `flock` elsewhere. The OS drops the lock of a process that dies, so a crashed
  run never leaves a slot taken and there is nothing to clean up. A waiter
  tries again every second.
- **The order is admission, run slot, machine slot.** A heavy gate first waits
  on the machine's load and for its run's `gate_slots` slot (both only with
  `parallel` above 1), then for a machine slot. None of the waits counts
  against the gate's `timeout_ms` or its duration.
- **The wait names the holder.** While it holds a slot, Kalfa writes
  `slot-<i>.json` beside it: `{"pid", "repo", "runId", "taskId", "gate",
  "startedAt"}`. A waiting gate journals `machine_slot_wait` with `heldBy`
  ("gate test of task T3 in /home/me/other (run …, pid …)") and `holders`, then
  `machine_slot_acquired` with `waitedMs`. `kalfa status --watch` and the panel's
  journal print both, and `kalfa status` lists open waits while the run is live.
- **A Kalfa inside a gate takes none.** A gate holding a slot gets
  `KALFA_IN_GATE_SLOT` in its environment, and a Kalfa started under it (a test
  suite that runs Kalfa) takes no slot: its gates are part of that gate, and
  waiting would wait for itself.
- Commands in `isolation.setup` take no slot.

### Machine load

Kalfa reads the machine's free physical memory and how busy its CPUs are
(`GlobalMemoryStatusEx` and `GetSystemTimes` on Windows, `/proc/meminfo` and
`/proc/stat` on Linux, `sysctl` and `vm_stat` on macOS, where the CPU is not
read). A figure it cannot read never holds anything back.

- **Lanes and heavy gates wait for room.** In a run with `policy.parallel`
  above 1, a new lane, and a heavy gate before it takes its slot, starts only
  while free memory is at or above `policy.min_free_memory_mb` (default: 25%
  of physical memory) and the CPU is not busier than `policy.max_cpu_busy`
  (default 0.9). Otherwise it waits, re-reading the machine every 5 seconds.
  The wait is journalled with the numbers (`load_wait`, then `load_admitted`
  with `waitedMs`), printed by `kalfa status --watch`, and listed by
  `kalfa status` while the run is live. A run cannot deadlock on it: the first
  lane, and any lane that starts when no other is running, is never held, and
  a heavy gate goes ahead when every running lane is waiting for one.
- **Heavy gates wait for room at parallel 1 too, for a while.** With
  `policy.parallel` at 1, a heavy gate (before it takes its machine-wide slot)
  also waits while free memory is below `policy.min_free_memory_mb` or the CPU
  is busier than `policy.max_cpu_busy`, re-reading every 5 seconds, journalled
  and shown the same way (`load_wait`, `load_admitted`, kind `gate`). Other
  programs, or another Kalfa run, may be what holds the memory, and one run
  cannot free it, so the wait is bounded by `policy.gate_load_wait_max_ms`
  (an integer, at least 0; default 300000, 5 minutes; 0 turns the wait
  off). When the bound runs out the gate starts anyway, and the run takes
  the load for the machine's baseline: its later heavy gates start under
  load at once, without waiting again, until a reading under every limit
  ends that. When the bound runs out: `load_admitted` gets
  `"underLoad": true` (described as "started under load"), the gate's
  `command_finished` and its record in the attempt get `startedUnderLoad`
  with the reason, and `gates/<name>.load.txt` is written beside its streams.
  A light gate (`heavy: false`) never waits, and a Kalfa run started inside
  another Kalfa run's heavy gate (`KALFA_IN_GATE_SLOT` set) does not wait at
  parallel 1.
- **Memory is sampled.** Every 10 seconds while a run is in progress, Kalfa
  writes memory used (and CPU busy, where known) to
  `.kalfa/runs/<run-id>/artifacts/machine.json`, with the peak:
  `{"runId", "intervalMs", "peak": {"usedMb", "at"}, "samples": [{"at",
  "usedMb", "freeMb", "totalMb", "cpuBusy"}]}`.
- **Failures under load are flagged.** The CPU is read every 2 seconds while a
  gate runs. When a gate fails and the CPU was busier than `max_cpu_busy`
  during it, the retry prompt says the failure happened under load and may be
  timing-related, below the gate's output.

### Cost

The run ceiling is shared. Each invocation's `--max-budget-usd` is its **share
of what is left**: Kalfa keeps a ledger of what it has granted to invocations in
flight (plus what their attempt has spent and not yet recorded), subtracts that,
and splits the rest evenly between the asking task and every running task that
has not asked yet. So N tasks cannot each spend the whole remainder, and the
grants never add up to more than is left.

Worst-case overshoot is therefore what each concurrent invocation can overrun
its own budget by — claude checks `--max-budget-usd` between turns, codex is
priced when a turn completes — so at most about **N model turns** past the
ceiling, against one turn one at a time. An invocation that runs out of its
*share* blocks that task (the run carries on, and what it did not spend goes
back to the others); only the real run ceiling stops the run.

`max_task_cost_usd` is per task and unaffected.

### Watching it

`kalfa status` counts and lists every running task with its worktree;
`status --watch` and the terminal tag each line with its task (`[T2]   gate
test pass`) once more than one can be in flight, and print landings, conflicts
and reverts as they happen. TASKS.md is rewritten at every landing, block and
skip rather than at every status change, because the run worktree must stay
still while a landing's gates run there; `kalfa status` is the live view.

### Ctrl-C and resume

Ctrl-C kills every running agent and leaves the tasks that were in flight
**running**, with their worktrees on disk — not blocked, not parked, not
replanned. `kalfa run --run-id <id>` then **restarts them from the run tip**:
any work in an interrupted worktree is committed to
`<run-branch>--<task>-interrupted` (nothing is thrown away silently), the
worktree and its branch are removed, and the journal says so (`task_restarted`).
Continuing from a half-finished builder's tree, cut from a tip that has since
moved, would be cheaper and less honest. This happens on resume whatever
`parallel` is now.

## `kalfa gc`

Every run leaves a worktree (and, with `policy.parallel` above 1, one per
task under `<run-id>.tasks/`), each with whatever `isolation.setup`
installed, and every attempt's artifacts under `.kalfa/runs/`. `kalfa gc`
removes what finished runs left:

```bash
kalfa gc                          # list what would go and the space it frees; deletes nothing
kalfa gc --yes                    # remove it
kalfa gc --keep 1 --older-than 7  # keep only the newest finished run; only runs over 7 days old
kalfa gc --artifacts --yes        # also remove each collected run's .kalfa/runs/<id>/artifacts/
kalfa gc --json                   # the plan (or, with --yes, the results) as JSON
```

- **A dry run by default.** Without `--yes`, gc only lists each run it would
  collect, its paths, the size of each and the total, and ends with
  `nothing deleted; pass --yes to remove`.
- **`--keep <n>`** keeps the newest n finished runs (default 3; `0` keeps
  none beyond the protected ones). **`--older-than <days>`** limits removal to
  runs that finished more than that many days ago. **`--artifacts`** also
  removes the collected runs' `.kalfa/runs/<id>/artifacts/`, and
  `--no-artifacts` keeps them when `isolation.gc.artifacts` is true.
- **What is protected.** A run that has not finished, the current run, a run
  held by a live lock, and every run of an unfinished autopilot chain or
  unfinished queue are never touched. Their reasons are in the `--json` plan's
  `kept` list. If the current run's state, or a chain or queue state file,
  cannot be read, gc refuses rather than guess; a finished run whose own
  `state.json` cannot be read is kept. The planning worktrees an ended queue left behind are
  collected whatever `--keep` and `--older-than` say, and only when the queue
  can prove it created them.
- **How it removes.** A worktree git lists goes through
  `git worktree remove --force`, then `git worktree prune`; if git refuses, the
  path stays and is reported. A run worktree with uncommitted changes is
  skipped and listed as such; a task worktree of a finished run is removed even
  so. An artifacts directory, and a run's worktree directory that git no longer
  lists, are deleted recursively, with no check for uncommitted changes.
- **Path checks.** Every path is resolved, links included, and must be
  strictly inside the worktree root or the `.kalfa/` state directory, when gc
  plans and again just before it removes; a path that resolves anywhere else
  is skipped and reported.
- **What it never deletes.** Branches: nothing in gc runs `git branch`, so
  every `kalfa/<run-id>` branch stays. Nor a run's `state.json`, so chain
  costs and the panel's History keep working.

`isolation.gc` in `kalfa.yaml` supplies the defaults, and a flag on the
command line wins over it:

```yaml
isolation:
  gc:
    keep: 3              # --keep; built-in default 3
    older_than_days: 14  # --older-than; built-in default: no age limit
    artifacts: false     # --artifacts; built-in default false
    auto: false          # true: collect, as with --yes, when a chain or queue ends
```

With `auto: true`, `kalfa auto` runs the same collection with `--yes`
semantics when a chain ends (not when it is interrupted), and
`kalfa auto --queue` runs it once more when the queue ends (not when it
stops resumably). It prints `gc: removed <n> worktrees, freed <size>`, and a
failure is only a warning. `auto` is `false` by default, so nothing is
collected unless you ask.

## Known limitations

- **A product is reviewed, not tested.** For a non-build task the reviewer's
  verdicts are the only judgement. For a `research` task Kalfa checks that each
  source exists and that quotations are in it, but nothing checks that a source
  supports the claim it is cited for. Nor does anything check that an image
  opens, has the `size` asked for or is not blank. Kalfa takes no screenshots by itself: a `design` needs
  them from its agent or from a gate with `outputs`, which can take them with
  `kalfa snap`, and those of a gate are kept only while artifacts are on.
- **Pages that need a login or JavaScript cannot be snapshotted.** Kalfa makes one
  plain request, so it gets the login page, or a page without the text that a
  script would add. Quotations from such a page fail.
- **A later run replaces snapshots.** When its research task has the same id as
  one of an earlier run, `docs/research/sources/<id>/` holds the new copies only.
  The earlier ones stay in git history.
- **Kalfa fetches any host the two lists allow**, internal ones included, and by
  default they allow every host. Put internal hosts in `policy.web_deny`.
- **The panel shows verdicts and products for the current run only.** For an
  older run, History has the words `reviewed, not tested` but not the criteria.
- **Kalfa cannot see whether a codex researcher really searched.** It turns web
  search on, but does not see what codex did with it, and an answer from memory
  looks the same. What checks the result is the citations gate: every source has
  to be there when Kalfa fetches it, and every quotation in it.
- **A `command` agent cannot undo a stray file.** One it wrote outside `output`
  stays for its next attempts, which then fail as well.
- **`web_allow` and `web_deny` do not limit what a codex researcher reads**, only
  what Kalfa itself fetches. The researcher is told the lists, and a citation of a
  host they refuse fails the attempt.
- **Capabilities are read from the tool lists, not from permissions.** A claude
  agent under `permission_mode: dontAsk` that has `WebFetch` in `tools` but not
  in `allowed_tools` is shown with `web`, and is refused when it uses it.
- **Codex cost is an estimate.** `codex exec` reports tokens, not dollars, so
  its share of every total is tokens times a price table — marked `~$x`
  everywhere it appears. The built-in prices will drift from the real ones and
  ignore plans and discounts; set `pricing` if it matters. A codex version
  that reports no usage, or a model with no price, makes the total a floor
  (`$x+`) again.
- **A codex call can overshoot its budget by one turn.** Codex reports usage
  when a turn completes, not as it accrues, so the kill on a running estimate
  is a backstop for long multi-turn runs rather than a meter: a single long
  turn is only priced once it has already been paid for. The ceiling checks
  Kalfa makes before every attempt and review are the real defence. Claude's
  `--max-budget-usd` is enforced by the CLI itself, between turns.
- **A claude reviewer is same-vendor review.** It works, it is read-only, and
  it catches real defects — but it is more likely than a codex reviewer to
  share the builder's blind spots. Prefer a different vendor when you have one.
  Its read-only Bash allowlist is prefix-matched (`git diff:*` also admits
  `git diff --output=<file>`); the write tools themselves are removed outright.
- **Parallel tasks pay for their isolation.** With `policy.parallel` above 1,
  every task worktree runs `isolation.setup` (an install per task, and per
  retry after a failed landing), and two tasks that touch the same lines will
  conflict — the later one is retried from the new tip and spends an attempt
  doing it. Plans with honest dependencies get the most out of it; a plan that
  is one long chain gets nothing. The ceiling's worst-case overshoot grows to
  about one model turn per lane. Within one run only: there is still one run
  lock and one `state.json` per repository, so two *runs* cannot share a
  checkout.
- **A landing's re-run gates are the task's own.** After a rebase over other
  work, the required gates of the landing task run on the combined tree. A
  breakage only another task's gates would catch is caught when that task
  lands next — or not at all, if it already has.
- **A worktree is a separate directory, not a sandbox.** The builder runs with
  `bypassPermissions` and a shell; nothing stops it from `cd`-ing into your
  checkout. Isolation keeps Kalfa's own operations — and the agent's default
  working directory — off your files; it does not contain a misbehaving agent.
- **Old worktrees stay until `kalfa gc` removes them.** With `keep: true` (the
  default) every run leaves a full checkout, plus whatever `setup` installed
  into it, under `.kalfa-worktrees/`. `kalfa gc --yes` removes those of
  finished runs beyond the newest few, but it runs on its own only when
  `isolation.gc.auto` is true, and then only when an autopilot chain or queue
  ends; after a plain `kalfa run`, nothing collects. It never deletes a
  branch, so the `kalfa/<run-id>` branches pile up until you delete them. Set
  `keep: false` to have each run worktree removed when its run finishes.
- **The run branch is checked out in its worktree.** Git will not check it out
  a second time, so `git checkout kalfa/<id>` in your own checkout fails until
  the worktree is removed. Merging, diffing and cherry-picking it work as usual.
- **Setup is yours to get right.** Kalfa detects the lockfile for `init` and
  warns when setup is missing, but anything else a gate needs — generated code,
  a `.env`, a build step — has to be in `isolation.setup` too, because nothing
  git ignores is in a worktree.
- **An older Kalfa does not know about worktrees.** Run state gained optional
  fields rather than a new schema version, so an older Kalfa resuming a
  worktree run would read it as an in-place run and work in your checkout.
  Resume with the version that started the run.
- **Windows path length.** A worktree is one checkout deeper than your repo;
  Kalfa passes `core.longpaths=true` to the commands that create it, but tools
  run inside it (npm, your gates) still need long paths enabled to go past
  260 characters. Set `isolation.dir` to a short path if that bites.
- **Artifacts stay until `kalfa gc --artifacts` removes them.** A long run
  keeps every attempt's transcript, gate output and diff under `.kalfa/runs/`.
  They are git-ignored, so they cost disk rather than history — but on a large
  plan that is real disk. `kalfa gc --artifacts --yes` (or
  `isolation.gc.artifacts`) removes `.kalfa/runs/<id>/artifacts/` of the runs
  it collects, and keeps each run's `state.json`, which gc never deletes;
  `kalfa run --no-artifacts` turns them off wholesale. Collection is by run
  count and age, not by size.
- **Redaction is a filter, not a guarantee.** It masks the values of
  secret-looking environment variables and the well-known credential shapes,
  chunk by chunk as output arrives — which means a secret split across a chunk
  boundary can slip through. Read an artifact before you paste it somewhere
  public.
- **No quality measurement.** The gates prove the code compiles, passes tests
  and survives review. Nothing measures whether the result is *good*. That
  judgement is still yours — which is what the morning diff is for. What can
  be measured is how often each mechanism fires: `bench/` runs fixed scenarios
  repeatedly and reports the rates, including the one number the claim check
  depends on and no test can produce. See `bench/README.md`.
- **The reviewer still produces false positives that nothing can settle.**
  The one class git can refute — a claim that this diff changed a file it did
  not touch — is now checked before a finding may block anything (see
  *Claims git can settle*). Everything else is a judgement: a bug that is not
  a bug, a convention that is not a convention. There is no second vote for
  those except on the final attempt, and no way for the builder to win an
  argument. When gates are green and only the review blocks, BLOCKED.md records
  the finding, the worker's answer to it, where the work is parked, and the
  attempt directory holding the reviewer's complete response and the diff it
  was shown — so you can adjudicate against the evidence rather than guess.
- **An agent can finish its work and refuse to exit.** Observed with
  `codex exec` 0.147.0: the reviewer wrote its findings one minute in and then
  never left. Kalfa no longer hangs on that — it kills the process tree at the
  timeout, and because `--output-last-message` is a completion signal, a
  timeout holding a written answer is treated as a review that happened rather
  than one that did not. But the task still pays the whole `timeout_ms` in
  wall-clock before that, and the run says so on the line: `codex produced its
  answer but did not exit`. If you see it every task, lower the reviewer's
  `timeout_ms` — it is the ceiling on what the misbehaviour costs.
- **Only the claude provider reports tool-level activity.** `claude -p` is run
  with `--output-format stream-json`, so every tool call the builder makes is
  an event you can watch. `codex exec --json` does emit item events, and they
  land raw in the reviewer's stdout artifact, but Kalfa reads only their token
  usage — so on the terminal a codex reviewer is still a silent four minutes
  with its command line, pid, stdout artifact and last-output time to go on.
  Kalfa says so rather than leaving the silence to be read as a hang.
- **An attempt is only counted once it finishes.** A run killed mid-builder
  leaves that attempt out of the task's record, so the board can show one
  fewer attempt than really happened. The journal records every attempt on
  entry, so `.kalfa/journal.jsonl` has the truth even when the board does not.
- **`max_attempts` resets on resume.** A task that had used two of three
  attempts before an interruption gets three more. That is usually what you
  want — you resumed for a reason — but it means the setting bounds a run
  rather than a task.
- **Nothing detects a genuine oscillation.** Every retry is now told what all
  its predecessors failed on — one line each, under `Already tried and
  failed` — so a worker can recognise a loop. Whether it acts on that is up to
  the model; Kalfa does not detect repetition itself and will happily spend
  all three attempts on it.
- **The ADR index still grows**, just far more slowly than a single log would.
  On a very long plan it is still a rising per-task cost, and nothing prunes
  or scopes it to the task at hand.
- **Nothing verifies that an agent actually recorded its decisions.** The
  contract requires it, but a task can pass every gate having quietly assumed
  something and written nothing down. Kalfa counts the records each task
  produces and `TASKS.md` says plainly when a run completed tasks and recorded
  nothing — which is the right outcome if the spec left nothing open, and
  indistinguishable from the wrong one. A live two-task run did exactly this.
- **A blocked task's decision records are in the stash, not your tree.** They
  are counted, `BLOCKED.md` says how many and where, and `TASKS.md` names them
  under *Needs you* — but `docs/adr/` itself will look empty, because the block
  parked the whole working tree. `git stash apply` brings the reasoning back.
- **The reviewer knows what is coming but not what happened.** It is given the
  titles of the tasks still to come, so it can flag a change that paints one of
  them into a corner — but it still sees only the current diff, not how the
  earlier tasks were solved.
- **An unparseable review blocks the task.** A reviewer that cannot be read is
  never treated as a pass, which means reviewer flakiness costs you tasks.
- **The planner is consulted once per block, not continuously.** It is asked
  only after a task has used all its attempts, and only about what has not
  run yet (see *When the plan is wrong*). A plan that is wrong in a way that
  never causes a block — a task that passes its gates and is still the wrong
  task — is never revisited. Nor is a done task: a revision cannot undo work
  that landed, however clearly a later block shows it was wrong.
- **On resume, the run's revision beats the plan file.** A replanned run
  resumed with `--run-id` follows its latest revision from run state, and a
  hand-edit to `kalfa.plan.json` made in between is ignored. To change the
  plan of a replanned run, start a new one.
- **`kalfa plan` validates structure, not judgement.** It checks that ids
  resolve, dependencies exist and there are no cycles. Nothing checks that the
  tasks are the right tasks.
- **The planner still invents dependencies; nothing can tell that it has.**
  On a six-task run it produced a strictly linear chain — every task depending
  on exactly its predecessor, including a documentation task that depended on
  the CLI task before it. The prompt tells it not to do this. It did it anyway,
  and the cost was real: when task 4 failed, tasks 5 and 6 were skipped for a
  dependency neither of them needed. `plan` and `validate` now report the shape
  and what it would cost (see *What a wrong dependency costs*), but that is a
  prompt to read, not a check — telling a real edge from an invented one needs
  to know what the code does.
- **Tasks that block can still cascade further than they should**, for the
  same reason. A replan can remove an edge that was not real, but only if the
  planner sees that it was not — and when replanning is off, out of
  `max_replans`, over the cost ceiling or fails, a skipped task is skipped on
  its declared dependency exactly as before. Kalfa prints the blast radius per
  task before the run.
- **`kalfa stop` trusts the pid in the lock.** The lock records a pid, not a
  process identity, so if a run crashed, left its lock behind and the OS reused
  the pid, `stop` would end that unrelated process tree. `status` and lock
  acquisition trust the pid the same way. `stop` names the pid only after it acts,
  so when the run died long ago, read `.kalfa/run.lock` first (ADR 0005).
- **Follow-up tasks are sized by finding count.** The split keeps all findings
  for the same primary file together, even if that file alone exceeds the
  target. Reopened findings share one final **Challenges to earlier decisions**
  task outside the split. Shared file references can still serialize tasks,
  and a small batch can still take more work than a task budget allows.
- **Autopilot leaves a stack of local branches.** Review and merge the final
  branch yourself. If eligible findings keep coming, the chain can stop on
  `stalled` or `max_rounds` with work still open. `converged` describes the
  configured severity threshold, and lower-severity findings can remain.
- **The panel's only access control is its token.** There are no accounts and
  no TLS. Anyone who has the URL `kalfa panel` printed — from terminal
  scrollback, shell history, a shared screen — and can reach 127.0.0.1 on this
  machine can run any allow-listed command, `kalfa run` included, until the
  panel is closed. Close it when you are done with it; the next launch makes a
  new token.
- **The panel is for a single user.** Every tab that has the token sees and
  drives the same jobs, and nothing records who started what. Two people
  sharing one panel would be cancelling and confirming each other's work.
- **The panel is not for exposure on a network.** It listens on loopback on
  purpose. Port-forwarding, tunnelling or reverse-proxying it publishes command
  execution on your machine behind one token sent over plain HTTP; its `Host`
  check refuses most proxied requests anyway, and that is not something to
  work around.
- **The panel's job history is in memory.** It keeps the last
  50 finished jobs, each with at most 4 MB of output (older output is dropped,
  and the job says so), and forgets all of it when the panel closes. A run
  started from the panel keeps its console only in `.kalfa/panel/run-*.log`,
  with stdout and stderr interleaved, and nothing deletes those logs.

## Development

```bash
go test ./...                       # no API calls
go vet ./...
go run ./internal/tools/gofmtcheck  # fails when a file under cmd/ or internal/ is not gofmt-formatted
go build ./cmd/kalfa
```

Kalfa itself needs no Node. The end-to-end suite in `internal/e2e` does: it runs
a small fake provider script with `node`, and a few tests use `node -e` gates,
so `go test ./...` needs `node` on PATH for those.

What the unit suite cannot do, because it needs the real CLIs, is the benchmark.
`bench/` is plain JavaScript run with `node` (no npm install); it drives the
binary `KALFA_BIN` names, else `kalfa` on PATH (see `bench/README.md`):

```bash
node bench/run.mjs --dry-run # do the benchmark fixtures still hold? free
node bench/run.mjs --repeat 5 --yes && node bench/report.mjs
```

`bench/` is the answer to *No quality measurement* above: fixed scenarios, run
repeatedly, reported as rates. Today's bugs are the argument for it — a
watcher that reported success over a running build, and an agent that hung a
run indefinitely, both passed a green suite and were found by running the
thing.

The runner tests drive a real git repository in a temp directory with the
agents stubbed. Git behaviour — commit per task, stash on failure, a clean tree
between tasks — is the part most worth testing, and mocking it would test
nothing.

### Developing Kalfa with Kalfa

Kalfa can run on its own repository; its last round of fixes (`kalfa stop`,
status liveness, `followup`, the chain cap) was built that way. Three rules made
that safe:

- **Run a frozen copy.** Run an installed, built binary (see *Install*), not
  `go run ./cmd/kalfa` from the checkout a task is changing. `go run` compiles
  whatever the checkout holds at that moment, so a task could change the Kalfa
  that is judging it, mid-run.
- **Deny the commands that would reach the runner.** This repository's
  `kalfa.yaml` adds `go install` of `./cmd/kalfa`, `kalfa run|stop|auto` and
  `go run ./cmd/kalfa run|stop|auto` to `policy.deny_commands`, for both Bash
  and PowerShell, so a builder cannot reinstall the runner or start or stop a
  run.
- **Keep old state loading.** A run started by the previous version must
  resume under the new one. `testdata/fixtures/state/` holds a real interrupted
  run's state (paths sanitized) that the suite loads and resumes.

After a self-hosted run lands, review and merge it like any other branch, then
build and install the binary again to pick it up.

## License

MIT
