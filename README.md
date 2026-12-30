# Kalfa

<p align="center">
  <img src="docs/assets/kalfa-mascot.webp" alt="Kalfa's mascot: a gopher in a K hoodie and headphones, working at a laptop beside a passing check" width="320">
  <br>
  <sub>Based on the Go gopher by Renée French, licensed under <a href="https://creativecommons.org/licenses/by/4.0/">CC BY 4.0</a>.</sub>
</p>

**Give it a goal in the evening, review a branch in the morning.**

Kalfa builds software with AI agents while you are not there. One agent writes
the code, your tests decide whether it works, and a second model reviews every
change. It never stops to ask you a question: when something is ambiguous it
makes the conventional choice, writes the decision down, and keeps going. You
review once, at the end, from a git branch with one commit per task.

It is a single Go binary that drives the `claude` and `codex` CLIs you already
have. Kalfa builds itself: its own port from TypeScript to Go, the parallel
runner and the crash recovery described below were written by Kalfa runs,
mostly overnight, and merged once their gates and reviews passed.

---

## Why it is different

Most AI coding tools are interactive: they work while you watch, and they stop
whenever they are unsure. Kalfa is made for the hours you are away.

**Nobody has to approve anything.**
- **Your tests are the gate.** Formatting, vet, type checks, the test suite:
  any red result goes back to the builder verbatim and it tries again.
- **Gates keep what they produce.** Declared outputs, such as screenshots,
  and the log of the server a gate runs against are saved per attempt, and
  the reviewer opens the screenshots.
- **A different model reviews every change**, ideally from another vendor
  (codex reviewing claude), so a shared misunderstanding is not waved through.
- **Reviews are checked against git.** A finding that claims something the diff
  does not show is discarded instead of costing the task. Before work is
  thrown away, the reviewer is asked a second time.
- **Test tampering is flagged.** A builder that edits a test or a check file is
  named in the report and the reviewer is told to verify, not trust, the change.

**It keeps going when things go wrong.**
- **A blocked task does not stop the night.** Its work is stashed, the
  reason is written down, the planner revises the tasks that depended on it,
  and the run moves on.
- **Questions become decision records.** Every assumption is an ADR in
  `docs/adr/`, so in the morning you see what it decided instead of asking.
- **Outages and crashes are resumable.** A provider outage waits and retries,
  then stops in a resumable state. `kalfa status` recognises a run whose
  process died. `kalfa service install` resumes it at logon after a reboot.
- **Every task starts with a fresh context.** A hundred-task run never fills a
  context window; memory lives on disk (commits, ADRs, the task board).

**It makes more than code.**
- **Research, designs, images and documents are tasks too.** A task of kind
  `research`, `design`, `asset` or `document` writes to its own output path.
  The goal names its criteria, and the reviewer gives a verdict on each.
- **Only an agent that can check a criterion may pass it.** Kalfa probes what
  each agent can do (`see`, `web`, `image_gen`). A visual criterion that no
  agent able to see reviewed blocks the task; it is never waved through.
- **Research is checked against its sources.** Web access is off until you
  turn it on, limited to the hosts you allow. Kalfa fetches every page a
  research document cites and keeps a copy. Its citations gate fails a
  missing source or a quotation that is not on the page.
- **Screenshots without a tool of your own.** `kalfa snap <url>` uses a
  Chromium browser on the machine, in a gate or by hand.
- **The report says what was checked how.** Work judged only by review is
  marked *reviewed, not tested*, never passed off as tested.

**It fits a project you already have.** `kalfa audit` finds the build, lint
and test commands in the project and its CI and runs them in a throwaway
worktree. It measures time and memory and reruns them to catch flaky ones.
It writes a report, a `kalfa.audit.yaml` with the checks that pass and the
failures already there as findings. Nothing in the project changes unless
you pass `--write`.

**It does more than one plan.**
- **Autopilot** (`kalfa auto`) follows up the review findings in further
  rounds until nothing worth fixing is left.
- **A queue of goals** (`kalfa auto --queue`) plans and builds a list of goals
  one after another, each on top of the last, all night.
- **Parallel lanes** (`policy.parallel`) run independent tasks at once, each
  in its own worktree, and land them on the run branch one at a time.
- **Spec and plan in one sitting.** `kalfa spec` asks its questions once,
  up front; `kalfa plan` turns the answers into a validated task graph.

**It is safe to leave running.**
- **Your checkout is never touched.** A run works in its own git worktree on
  its own branch; you can keep coding in your checkout all night.
- **It never pushes** and never touches a remote. Commands that git cannot
  undo (`git push`, `reset --hard`, `clean`, `rm -rf`, `publish`) are denied
  to the builder mechanically, even with permissions bypassed.
- **Nothing is lost.** One commit per task, abandoned work in `git stash`,
  and the run branch only ever moves forward.
- **Costs are capped** per task and per run, with a share kept back so a
  review is never cut off by the builder's spending.
- **It respects the machine.** Agents and test commands run in a Windows job
  object or a POSIX process group and die with their attempt. Heavy gates
  share slots, every lane gets a CPU share, and a new lane waits while memory
  is low.

**You can see everything it did.** Every attempt keeps its transcript, gate
output, diff and review findings. `kalfa status --watch` follows a run from
any terminal, `kalfa panel` serves a local web page for it, and a `notify`
command tells you when it needs you.

## How a task runs

```
for each task, in dependency order (or in parallel lanes):

    builder writes the code              claude
        ↓
    gates run                            your format, lint, type and test commands
        ↓ green                          red? the failure goes back, try again
    reviewer reads the diff              codex, or a read-only claude
        ↓ nothing blocking               claims the diff does not support are dropped
    commit, next task

    research, design, asset or document task:
    the agent writes only to its output, the gates and the citations gate run,
    the reviewer judges each criterion, the report says "reviewed, not tested"

    out of attempts? stash the work, write down why,
    replan what depended on it, keep going
```

## Quick start

Install the binary (Go 1.27 or later), or download one from
[Releases](https://github.com/singoesdeep/kalfa/releases):

```bash
go install github.com/singoesdeep/kalfa/cmd/kalfa@latest
```

### Requirements

A git repository with at least one commit, the
[`claude`](https://claude.com/claude-code) CLI (2.1 or later) logged in, and
optionally the [`codex`](https://github.com/openai/codex) CLI as a reviewer
from another vendor. Kalfa shells out to these CLIs, so it uses the
credentials you already have.

### First run

```bash
cd your-project
kalfa doctor                     # is this repo and machine ready?
kalfa audit --write              # an existing project: its own checks become the gates
kalfa init                       # or a new one: kalfa.yaml, a plan template, the agent skill
kalfa spec "add rate limiting to the webhook dispatcher"
kalfa plan                       # tasks, from the spec
git commit -am "spec and plan"   # the run starts from HEAD
kalfa auto                       # go to bed
```

In the morning:

```bash
kalfa status                     # what got done, what needs you, where the branch is
git log --oneline main..kalfa/<id>
git diff main...kalfa/<id>
```

and in the run's worktree, `TASKS.md` (the board), `docs/adr/README.md` (every
decision it made) and `BLOCKED.md` (what it would not do, and why).

## Commands

| Command | What it does |
|---|---|
| `kalfa doctor` | Check the repo, the machine, the agent CLIs and what each agent can do. Spends nothing |
| `kalfa audit [--write]` | Run an existing project's own checks, write a report and a config with those that pass |
| `kalfa init` | Write a starter `kalfa.yaml`, plan and agent skill |
| `kalfa snap <url>` | Take a screenshot of a page with a browser on this machine, for example in a gate |
| `kalfa spec "<goal>"` | Ask its questions once, write `docs/PRD.md` and `docs/SPEC.md` |
| `kalfa plan [goal]` | Write a validated plan |
| `kalfa validate` | Check config and plan, show the execution order and parallel schedule |
| `kalfa run` | Run the plan once |
| `kalfa auto` | Run the plan and follow up review findings in further rounds |
| `kalfa auto --queue` | Plan and build every goal in `kalfa.queue.json`, one on top of the other |
| `kalfa auto --resume [--if-needed]` | Continue an interrupted, crashed or provider-stopped chain or queue |
| `kalfa queue add\|list\|remove\|skip` | Manage the goal queue |
| `kalfa status [--watch] [--json]` | Where a run got to, and whether it is still alive |
| `kalfa stop` | Stop the active run and leave it resumable |
| `kalfa followup` | Turn a run's review findings into a follow-up plan |
| `kalfa panel` | A local web page for running commands and watching runs |
| `kalfa service install\|uninstall\|status` | Resume crashed work automatically at logon |
| `kalfa gc` | Remove the worktrees of finished runs (only with `--yes`) |
| `kalfa contract` | Print the autonomy contract every agent is given |

Every command has `--help`. The full list of flags is in the
[guide](docs/GUIDE.md#use).

## Configuration in brief

`kalfa init` writes a commented `kalfa.yaml`. The parts you will change first:

```yaml
agents:
  builder:  { provider: claude, model: opus, permission_mode: bypassPermissions }
  reviewer: { provider: codex, sandbox: read-only }   # another vendor reviews

gates:                          # what replaces your approval
  - name: lint
    run: npm run lint
  - name: test
    run: npm test

policy:
  max_attempts: 3
  parallel: 1                   # independent tasks at once
  max_run_cost_usd: 25
  max_task_cost_usd: 5
  web: false                    # true lets research tasks read the web
```

A task whose product is not code says so in the plan:

```json
{ "id": "T3", "title": "Compare three rate-limit libraries", "kind": "research",
  "output": "docs/research/rate-limits.md",
  "criteria": ["names at least three maintained libraries",
               "every claim about a library cites its documentation"] }
```

## Learn more

The [full guide](docs/GUIDE.md) covers everything in detail:

- [How it works](docs/GUIDE.md#how-it-works) and [why two vendors](docs/GUIDE.md#why-two-vendors)
- [Watching a run](docs/GUIDE.md#watching-a-run-you-are-not-sitting-in-front-of), [the panel](docs/GUIDE.md#the-panel) and [if the machine dies](docs/GUIDE.md#if-the-machine-dies)
- [Planning](docs/GUIDE.md#planning-the-one-sitting), [the plan format](docs/GUIDE.md#the-plan-format) and [when the plan is wrong](docs/GUIDE.md#when-the-plan-is-wrong)
- [Tasks whose product is not code](docs/GUIDE.md#tasks-whose-product-is-not-code), [what an agent can do](docs/GUIDE.md#what-an-agent-can-do-capabilities), [the researcher](docs/GUIDE.md#the-researcher-agentsresearcher) and [screenshots](docs/GUIDE.md#screenshots-with-kalfa-snap)
- [Auditing an existing project](docs/GUIDE.md#auditing-an-existing-project)
- [Following up review findings](docs/GUIDE.md#following-up-review-findings), [autopilot](docs/GUIDE.md#autopilot-leaving-it-overnight) and [the goal queue](docs/GUIDE.md#leaving-a-list-of-goals-overnight)
- [Running tasks in parallel](docs/GUIDE.md#running-tasks-in-parallel)
- [Safety](docs/GUIDE.md#safety), [configuration](docs/GUIDE.md#configuration) and [known limitations](docs/GUIDE.md#known-limitations)
- [Developing Kalfa with Kalfa](docs/GUIDE.md#developing-kalfa-with-kalfa)

## License

See [LICENSE](LICENSE).
