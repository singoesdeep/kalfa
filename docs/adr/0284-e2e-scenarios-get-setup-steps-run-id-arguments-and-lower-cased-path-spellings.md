# 0284. End-to-end scenarios get setup steps, `<RUN_ID>` arguments, a no-git flag and lower-cased path spellings

- **Status:** accepted
- **Task:** T19
- **Reversal cost:** moderate

## Context
T19 adds the scenarios run-blocked-resume, followup, queue,
stop-and-status-empty, watch-finished, auto-converges, plan-prompt,
panel-bad-port and gc-list to the end-to-end suite of ADR 0283. The scenario
format that ADR defines could not express several of them:

- A resume must pass the run id of an earlier step (`run --run-id <id>`), and
  the id is only known once that step has run.
- run-blocked-resume must change `check.cjs` between two invocations, and
  watch-finished must break a gate between its two runs.
- "panel outside a git repo" needs a directory without `git init`.
- gc-list and watch-finished make two runs. Run ids have one-second
  resolution (`makeRunId`), and the harness refused any scenario that left
  more than one directory under `.kalfa/runs/`.

Generating the goldens also showed three things the task did not anticipate:

- `kalfa gc --json` prints its `roots` lower-cased on Windows. `canonical` in
  `src/gc/gc.ts` (and `src/runner/workspace.ts`) lower-cases on win32,
  because it compares paths that way. The lower-cased repository path is not
  one of the spellings in ADR 0283's rule 2, so it reached the golden as
  `c:\\users\\...\\repo\\.kalfa`. The leak check missed it because it
  compares case-sensitively.
- A blocked run is a *finished* run: it has `finishedAt`, and `status` says
  `finished`. A plain `kalfa run` after it prints the fresh-run note and starts
  a second run. It never prints the "interrupted and never finished" refusal,
  which needs a run with no `finishedAt`. A second run would also take over
  `.kalfa/state.json`, so a later `<RUN_ID>` would name it, not the blocked
  run.
- The panel checks for a git repository before it parses `--port`
  (`src/panel/command.ts`). In a directory that is not a repository,
  `--port 70000` therefore never reaches the port check.

## Decision
**Scenario format, in both `scripts/e2e-parity.mjs` and `internal/e2e`:**

- A step with no `args` is a setup step and is not recorded. It sleeps
  `sleepMs` (optional), writes `write` (optional, `{relPath: content}`) into
  the repository, then, if `commit` is given, runs `git add -A` and
  `git commit -q -m <commit>`.
- In a step's `args`, `<RUN_ID>` is replaced by the `runId` of
  `.kalfa/state.json` as it is just before that step. A missing file or id is
  an error. The golden records the args as written, placeholder included.
- `"git": false` at the top level skips `git init`, and with it the initial
  commit.
- The "more than one run" refusal now applies only to a collected path that
  contains `<RUN_ID>`, the one place where it is ambiguous.
- The generator takes optional scenario names on its command line and
  regenerates only those. With no names it regenerates every scenario.

**Normaliser, one addition (paths only):** `pathForms`, in the script and in `normalize.go`, also
adds the lower-cased form of every spelling it produced. So
`c:\users\...\repo` becomes `<REPO>` like the original case, and rule 3 then
writes the tail with `/`. Lower-casing on Linux finds nothing new in practice.
It is applied there too so the two normalisers stay one rule set.
`normalize-cases.json` has a `repo-lower-cased` vector for it, and
`TestNormalizeRules` has a matching case. The leak check uses `pathForms`, so
it now also catches a lower-cased leak. No other rule changed.

**Scenario choices:**

- run-blocked-resume: the gate is `node check.cjs` and exits 1, so `run`
  exits 2 with the resume line. Next, `check.cjs` is fixed *without*
  committing. A plain `run` then prints what the TypeScript prints after a
  finished run: the fresh-run note, then the dirty-tree refusal, exit 1. That
  refusal creates no second run. Then the fix is committed, and
  `run --run-id <RUN_ID>` resumes the blocked run and exits 0. The task's
  order, committing before the plain `run`, would have started a second run
  and lost the run id. Because of the above, the "interrupted" refusal is
  never printed here.
- `policy.replan: false` in every run scenario. Otherwise a blocked task
  consults the planner, which is the same fake claude: it spends scripted
  responses and makes the call count depend on the replanner.
- followup runs `followup` once to record the refusal to overwrite
  `kalfa.plan.json` (exit 1), then `followup --force`.
- panel is split. panel-bad-port runs `--port 70000` and `--port abc` in a
  repository. panel-outside-git (`"git": false`) runs `--port 0` and
  `--port 70000`, and both are refused as "not a git repository".
- gc-list adds `gc --keep 1` and `gc --keep 1 --json`. With the default
  `keep` of 3, two runs leave nothing to list.
- Two runs in one scenario are separated by `{"sleepMs": 1100}`, so their
  ids differ.
- plan-prompt leaves out `plan --print-prompt` with no goal argument. With
  `docs/SPEC.md` present, the TypeScript makes the goal
  `See ${SPEC_PATH} — it is authoritative.`, where
  `SPEC_PATH = join('docs', 'SPEC.md')`. That prints `docs\SPEC.md` on Windows
  and `docs/SPEC.md` on Linux, so no one golden fits both. The Go port does
  the same (`spec.SPECPath` is `filepath.Join`). The rule 3 conversion of
  `\` applies only under `<REPO>`/`<TMP>`, and widening it to bare relative
  paths would loosen the normaliser. The steps with a goal, with and without
  the spec, stay in.

## Consequences
- Scenarios can now script a multi-invocation session: fix, commit, resume.
  The setup steps run identical git commands on both sides, so their commits
  appear in `branches` (`fix check`, `break check`).
- `<RUN_ID>` in args always means "the run `.kalfa/state.json` names now".
  A scenario that starts a second run before a `<RUN_ID>` step gets the
  second run's id.
- The 1100 ms sleeps add about two seconds to the suite.
- The lower-case rule would also hide a Go bug that printed a path in the
  wrong case, where the TypeScript prints its original case. The suite no
  longer checks path case.
- The goldens were generated and checked on Windows only. The backslash
  audit of the goldens found no other platform-dependent text, but no Linux
  run has confirmed this.
- The goal-less `plan --print-prompt` stays covered only by unit tests.

## Alternatives considered
- **`{argsFrom: 'lastRunId'}` instead of a `<RUN_ID>` placeholder.** It
  covers only "the whole argument is the id". The placeholder reuses the
  spelling collect paths already use.
- **Recording setup steps in the golden.** They have no output of their own,
  and recording them would add empty entries.
- **Running the plain `run` after the fix commit, as the task wrote it.**
  It starts a second run, and the resume then targets the wrong run.
- **Skipping lower-cased spellings and dropping `gc --json`.** The JSON plan
  is the part of `gc` most worth checking, and a lower-cased path is still
  only a path.
- **Normalising `docs\` to `docs/` everywhere.** It is not a path under a
  placeholder, so it would rewrite arbitrary text, and that loosens the
  normaliser beyond paths.
