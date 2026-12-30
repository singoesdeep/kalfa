# `kalfa audit`: bring an existing project under Kalfa

> **Status: partly built.** A1, A2 and A4 are merged (PR #28): `kalfa audit`
> detects, runs and writes; see [docs/GUIDE.md](GUIDE.md#auditing-an-existing-project).
> Not built yet: A3, the deep read by an agent, and A5, re-running against an
> existing config.

`kalfa init` writes a generic starter. It knows nothing about the project:
the user has to work out the build, test and lint commands, how long they
take, which of them already fail, and what the project's conventions are,
then write `kalfa.yaml` by hand. For a project that already exists, that is
most of the work of adopting Kalfa, and getting it wrong costs a night: a
gate that is red before the run starts blocks every task, and a gate that
takes twenty minutes times out.

`kalfa audit` does that work. It inspects the project, runs its checks for
real, and writes three things:

- a report a person reads;
- a `kalfa.yaml` whose gates are known to pass today;
- the problems it found, in the findings ledger, ready to become a plan.

## Ground rules

- **Read-only towards the project.** The audit never edits tracked files.
  It runs commands in a throwaway worktree of `HEAD` (the same isolation as
  a run), and writes only `docs/AUDIT.md`, `kalfa.audit.yaml` and
  `kalfa.findings.json`. It writes nothing until the user passes `--write`:
  without it, everything goes to `.kalfa/audit/<id>/` and the paths are
  printed.
- Commands it runs are the project's own, found in the project's files. It
  installs nothing and fetches nothing, unless `--setup` is given and
  `isolation.setup` (or the detected install command, shown first) is
  allowed to run.
- Heavy commands take gate slots and the machine-wide slot (ADR 0331) like
  any gate.
- Go, no new module dependencies. Tests use fixture repositories and stub
  agent CLIs.

## A1. Detection

From the files in the repository, with no model:

- languages and package managers: `go.mod`; `package.json` with its
  lockfile (npm, pnpm, yarn, bun); `pyproject.toml`, `requirements*.txt`,
  `uv.lock`; `Cargo.toml`; `pom.xml`, `build.gradle*`; `*.csproj`;
  `Gemfile`; `composer.json`; and monorepo layouts (workspaces, `go.work`).
- candidate commands, by source:
  - `package.json` scripts (`build`, `test`, `lint`, `typecheck`, `e2e`);
  - `Makefile` and `justfile` targets with those names;
  - the commands in `.github/workflows/*.yml` and other CI files. CI is the
    best evidence of what the project considers its checks;
  - the language defaults (`go build ./...`, `go vet ./...`,
    `go test ./...`, `cargo test`, `pytest`).
- what the project already has: CI, formatter and linter configs, pre-commit
  hooks, a `CLAUDE.md` or `AGENTS.md`, docs, a licence.

Each candidate keeps where it came from, so the report can say "from
.github/workflows/ci.yml line 31".

## A2. Running the checks

For each candidate command, in the worktree:

- run it once with a generous timeout (default 20 min, `--timeout`);
- record the exit code, duration, peak memory where the OS reports it, and
  the tail of its output;
- run a passing test command a second time with `--flaky` (default on for
  test commands under 10 minutes). Different results mean the command is
  flaky, and the report names the tests that changed when the output shows
  them.

A command that cannot start (a tool not installed) is recorded as such, not
as a failure of the project.

## A3. The deep read (`--deep`, default on when an agent is configured)

A read-only agent (the reviewer's settings: read-only, no shell beyond what
the reviewer already has) reads the repository with the detection and run
results in hand, and writes structured findings:

- an architecture map: the main packages or modules and what each is for;
- conventions a builder must follow (naming, error handling, test style,
  generated files never to edit by hand);
- risk: code with no tests near it, very large files, TODO/FIXME clusters,
  secrets committed in the tree, dependencies far out of date;
- gaps between what the docs say and what the code does.

Every finding cites `file:line`, and Kalfa verifies the citation exists, as
verify_review_claims does for review findings; an unverifiable finding is
dropped and counted. Cost is capped by `--max-cost` (default 3 USD) and
reported.

## A4. What it writes

- **`docs/AUDIT.md`**, for a person. Its sections:
  - what the project is;
  - how to build and check it: every command, its source, a pass/fail mark,
    its time and whether it is flaky;
  - what is broken today;
  - the conventions;
  - the risks;
  - what the audit could not run, and why.
- **`kalfa.audit.yaml`**, a complete config:
  - gates are the commands that passed, in a sensible order (format, vet or
    lint, build, test, e2e);
  - each gate's timeout is three times its measured time, at least 2 minutes;
  - `heavy: true` on commands that took over 30 s or over 1 GB;
  - a flaky gate is left out and named in a comment;
  - a failing command is left out and named in a comment, with the finding
    that fixes it;
  - the agents follow what `kalfa init` would choose on this machine;
  - `parallel` follows the measured memory: 1 when one test run needs over
    a quarter of RAM.

  It is a separate file so an existing `kalfa.yaml` is never overwritten.
  `--write` copies it to `kalfa.yaml` only when none exists.
- **`kalfa.findings.json`**, with a finding per failing check, flaky test and
  deep-read risk, merged with the ledger's existing entries.
  `kalfa followup --plan` and `kalfa plan "fix what the audit found"` then
  turn them into a plan, so the first night on an old project can be making
  its checks green.
- **Conventions for the builder.** The conventions section is written to
  `docs/AUDIT.md`. The builder prompt lists it as required reading when the
  file exists, so every later run follows the project's style without the
  user writing a `CLAUDE.md`.

## A5. Re-running

`kalfa audit` on a project that already has `kalfa.yaml` compares the
config's gates with what it measured. It reports gates that now fail,
timeouts that are too tight for the measured time, and new commands in CI
that are not gates. It changes nothing without `--write`. `kalfa doctor`
suggests `kalfa audit` when `kalfa.yaml` is the untouched `kalfa init`
starter.

## Command

```text
kalfa audit [--write] [--deep|--no-deep] [--setup] [--timeout <min>]
            [--no-flaky] [--max-cost <usd>] [--json]
```

Exit 0 when the audit completed, whatever it found; 1 when it could not
run (not a git repository, worktree creation failed).

## Tests

- Detection on fixture repositories: Go, a pnpm workspace, Python with
  `uv`, a CI workflow with matrix jobs, a repository with none of these.
- Running: a passing, a failing, a missing-tool and a flaky stub command,
  each recorded correctly; timeouts and heavy flags derived as stated.
- Nothing tracked changes, with and without `--write`. `--write` never
  overwrites an existing `kalfa.yaml`.
- The deep read against a stub agent: a finding with a valid `file:line` is
  kept and one citing a missing line is dropped.
- The generated `kalfa.audit.yaml` passes `kalfa validate`.

## Non-goals

- Fixing anything. The audit finds problems; a run fixes them.
- Security scanning beyond committed secrets. Projects that want a scanner
  run it as a gate, and the audit picks it up from CI like any check.
