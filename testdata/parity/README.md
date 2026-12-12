# Parity goldens

Inputs here are hand-written. The goldens next to them were generated from
the TypeScript implementation as of commit
`6a692f3da48769f0f4f1bedf0990f88a0258bfef` (`kalfa: start T2`), the last
commit before the cutover removed it (ADR 0307). The Go tests load the same
inputs and must produce the same goldens (docs/GOPORT.md, "Parity tests").

## They are frozen

The generators (`scripts/parity.mjs`, `scripts/e2e-parity.mjs`) and the
TypeScript they imported are gone, so nothing regenerates these files. They
are fixed test data, maintained by hand with the Go behaviour: when Go
behaviour changes on purpose, edit the golden in the same commit and say why
in an ADR in `docs/adr/`. To see what a golden looked like as generated, read
it at the commit named above.

## The rule

**An unintended Go difference is a failing Go test, never an edited golden.**
A golden may change only when the Go behaviour changed on purpose, or when
the golden is wrong, and in either case an ADR in `docs/adr/` says why.

The layout below names the TypeScript functions and scripts that produced
each golden. Read those names as history: they say what a golden meant when
it was generated.

## Layout

| Directory | Input | Golden |
|---|---|---|
| `config/<case>/` | `kalfa.yaml` | `expected.json` from `loadConfig(caseDir)`: `{"ok":true,"config":…}` or `{"ok":false,"error":…}`. Invalid YAML stores `{"ok":false,"errorPrefix":…}` instead, holding only the text up to and including `is not valid YAML: ` (ADR 0158). |
| `plan/<case>/` | `kalfa.plan.json` | `expected.json` from `loadPlan`, `topoOrder` and `formatDepWarnings`: `{"ok":true,"plan":…,"order":[ids],"depWarnings":[lines]}` or `{"ok":false,"error":…}`. |
| `validate/<case>/` | `kalfa.yaml`, `kalfa.plan.json` | `expected.txt`: stdout of `kalfa validate -c kalfa.yaml -p kalfa.plan.json`, run with the case directory as cwd. |
| `state/` | `<name>.state.json` | `<name>.expected.json`: `{"loaded":…,"rewritten":…,"costUsd":…}`. `loaded` is what `readStateFile` returns. `rewritten` is the exact text `StateStore` writes after it loads the file into a temp `.kalfa/` and saves it with a no-op `setRunMeta({})`. `costUsd` is `recordCostUsd(record)`. |
| `journal/` | `events.jsonl` | `describe.expected.json`: `[{"index":i,"line":describe(event) or null}]`. The script fails if any event type `describe()` handles has no event in the input. |
| `prompts/` | `cases.json`: an array of `{name, fn, args}` with `fn` one of `task`, `retry`, `review`. `args` holds the named arguments (`task`, `gateCommands`, `completed`, `adrInstructions`, `attempt`, `feedback`, `prior`, `protectedCallout`, `upcoming`, `diff`); `task` lists every field and goes through `TaskSchema.parse`, and a left-out argument is passed as `undefined` (ADR 0180). | `<name>.expected.txt`: the exact string `taskPrompt`, `retryPrompt` or `reviewPrompt` returns, no trailing newline added. `autonomy-contract.expected.txt`: `AUTONOMY_CONTRACT`. `review-output-schema.expected.json`: `JSON.stringify(REVIEW_OUTPUT_SCHEMA)`, no trailing newline. Inputs carry no carriage returns: `.gitattributes` stores text as LF, so a CRLF golden would not survive a commit. |
| `review/` | `cases.json`: lists keyed by function: `parseReviewPayload` (`{name, text}`), `formatFindings` and `blockingFindings` (`{name, findings}`), `normalizeClaimPath` (strings), `checkFindings` (`{name, findings, changedFiles}`), `sameFinding` (`{name, a, b}`) and `detectNonConvergence` (`{name, rounds}`). | `expected.json`: the same keys, one entry per input: `{name, findings}` (null when `parseReviewPayload` returns undefined), `{name, text}`, `{name, minor, major, blocker}` (`blockingFindings` at each threshold), `{input, output}`, `{name, checked, discardedLines}` (`checkFindings` and `formatDiscarded` of its `discarded`), `{name, same}` and `{name, result}` (null when `detectNonConvergence` returns undefined). |
| `agents/` | `cases.json`: lists keyed by section, each case `{name, ...}` with a unique name (ADR 0186). `claudeArgs` (`agent` parsed with `AgentSchema` or `config` parsed with `ConfigSchema` for its reviewer, and `extras`: `systemPromptFile`, `jsonSchema`, `settingsFile`, `maxBudgetUsd`), `codexArgs` (`agent` or `config`, `schemaPath`), `quoteForCmd` (`input`), `formatBudget` (`usd`), `denySettings` (`commands`, or `DEFAULT_DENY_COMMANDS` when left out), `claudeTranscripts`, `codexMessageFromJsonl` and `codexUsage` (`transcript`, a file in `transcripts/`; `codexUsage` also has `agent` and optional `pricing` for `priceFor`), `toolEventsFromLine` (`line`), `codexOutcome` (`input`), `classifyProviderFailure` (`messages`), `codexProviderFailure` (`stdout`, `stderr`), `providerResetAt` (`message`) and `describeAbort` (`subtype`). Reset hints all name their zone or are relative: a zone-less time depends on the machine's time zone. | `expected.json`: the same sections, sorted by name, each entry `{name, ...result}` with every absent optional written as `null`: `{args, quoted}` (`quoted` is `args.map(quoteForCmd)`), `{args}`, `{input, output}`, `{usd, output}`, `{settings}`, `{stream, result}` (`parseClaudeStream` and `parseClaudeResult` of the same file), `{events: [{name, detail}]}` (without `at`, which reads the clock), `{seen, total, price, costUsd}` (`CodexUsage` fed each line of the file, then `priceFor` and `estimateCostUsd`), `{message}`, `{result}`, `{failure}`, `{message, resetAt}` (`providerResetAt` at a fixed now of `2026-12-05T16:00:00Z`, as `toISOString()`) and `{subtype, text}`. |
| `adr/` | `cases.json`: lists keyed by function: `parseAdr` (`{name, fileName, content}`), `renderAdrIndex` (`{name, entries}`, each entry `{number, title, status, task?, file}`), `adrInstructions` (`{name, next, taskId}`), `applyAdrRenumbering` (`{name, text, mapping}`, `mapping` a list of `{from, to}`, either `0007-slug.md` or a bare `0007`) and `citesAdr` (`{name, text, num}`). | `expected.json`: the same keys, one entry per input: `{name, entry}` (null when `parseAdr` returns undefined), `{name, text}` for `renderAdrIndex`, `adrInstructions` and `applyAdrRenumbering`, and `{name, cites}`. `adrInstructions` names `ADR_DIR`, which is `docs\adr` on Windows; the golden writes every `ADR_DIR` as `docs/adr`, and the Go test puts its own `adr.Dir` back before comparing (ADR 0208). |
| `board/<case>/` | `plan.json` (through `PlanSchema.parse`) and `state.json` (through `readStateFile`). The cases are `fresh` (nothing started), `mixed` (done, blocked with a stash ref and ADRs, blocked on a branch, skipped and running tasks, every last-attempt outcome, integer-like task ids, `costIncomplete` and `costEstimated`, `parallel: 3`), `replanned` (retired tasks, revised and failed replans, `activePlan`, finished with a task still running), `all-done` (finished, no decisions recorded) and `landed-over-review`. | `expected.json`: `{"board": renderBoard(plan, record), "plain": renderBoardPlain(plan, record), "plainInterrupted": renderBoardPlain(plan, record, {interrupted: true})}`. The Go test compares each string byte for byte. |
| `gc/` | none: the sizes are fixed in `scripts/parity.mjs` (0, 1, 1023, 1024, 1536, 1048576, 5905580032, 3298534883328, 1125899906842624). | `format-bytes.json`: `[{bytes, text}]`, `text` being `formatBytes(bytes)`. |
| `followup/` | `cases.json`: `plans`, ledger-entry cases `{name, runId, round, open, ledger?, maxFindingsPerTask?}` (several areas and a root file, fileless findings next to a `(no file)/a.ts` area, an oversized file split by `maxFindingsPerTask`, rejected entries reopened into a challenges task, a case with only challenges, and an empty case); `trend`, a fixed list of `{round, findings, costUsd}` with `null` for an unknown cost; and `sourceArea`, file inputs with `null` for undefined. | `<name>.plan.json`: `JSON.stringify(buildFollowupPlan(runId, round, open, ledger, maxFindingsPerTask), null, 2)` with no trailing newline, absent when it returns undefined. `<name>.findings.md`: `renderFindingsDoc(runId, round, open)`. `trend.txt`: `renderTrend` of the trend with each `null` cost passed as undefined. `sourceArea.json`: `[{input, area}]`. The Go test compares each file byte for byte. |
| `doctor/` | `cases.json`: an array of `{name, report}`, each a `DoctorReport`: the three reports of `tests/doctor-render.test.ts`, one with every status (a non-BMP label, an empty detail, trailing spaces, a multi-line detail, `lines: []` and an empty remedy), and an empty report. | `<name>.txt`: `renderReport(report)`, no trailing newline. The Go test compares each file byte for byte. |
| `init/` | none: the templates come from `src/config/templates.ts`. | `config-codex.yaml` (`exampleConfig({codexAvailable: true})`, which is also `EXAMPLE_CONFIG`), `config-no-codex.yaml` (`exampleConfig({codexAvailable: false})`), `plan.json` (`EXAMPLE_PLAN`) and `SKILL.md` (`AGENT_SKILL`), each the exact string. The Go test compares the `internal/config` constants byte for byte (ADR 0250). |
| `render/` | `events.json`: event streams keyed by name (`serial`, which has an event of every type `render.ts` handles, as the script checks, and `parallel`, whose `run_start` turns lanes on). | `expected.json`: `{stream: {plain, verbose, jsonl, jsonlVerbose}}`, the text `createRenderer` writes for each stream in each mode. The clock-read `at` of each jsonl line is written as `2026-12-10T00:00:00.000Z`, and the Go test renders with that time (ADR 0258). |
| `cli/` | none: the argv cases are `CLI_ERROR_CASES` in `scripts/parity.mjs`, each failing or exiting while commander parses it, so no action runs. | `errors/cases.json`: those argv arrays (no program name). `help/<names joined by '-'>.txt`: `helpInformation()` of every command at width 80 (`kalfa.txt`, `kalfa-queue-add.txt`, ...). `errors/expected.json`: `[{args, stdout, stderr, exitCode}]` from `buildProgram().parseAsync(args, {from: 'user'})` with `exitOverride()` and captured output at width 80. The Go test runs `cli.Run` with the help path plus `--help`, and with each argv, and compares byte for byte. |

## End-to-end scenarios

`e2e/<name>/scenario.json` is a scripted session:

```json
{
  "files": {"relPath": "content"},
  "git": true,
  "commit": true,
  "providers": {"claude": [{"stdout": "", "stderr": "", "exitCode": 0, "write": {"relPath": "content"}}]},
  "steps": [
    {"args": ["run"], "stdin": "optional"},
    {"sleepMs": 1100, "write": {"relPath": "content"}, "commit": "message"},
    {"args": ["run", "--run-id", "<RUN_ID>"]}
  ],
  "collect": {"files": ["TASKS.md", ".kalfa/state.json"], "branches": true}
}
```

`"git": false` skips `git init` (and the initial commit). A step without
`args` is setup between invocations and is not recorded: it sleeps `sleepMs`,
writes `write` into the repository, then commits everything as `commit` when
that is given. In a step's `args`, `<RUN_ID>` is the `runId` of
`.kalfa/state.json` just before the step runs; the golden keeps the
placeholder (ADR 0284).

`internal/e2e` sets each scenario up the way `scripts/e2e-parity.mjs` did
when it generated the goldens. A temp root holds `repo/`, `bin/`, `e2e/`, `home/` and `gitconfig`. The
repository gets `git init`, the files and one commit named `initial`. For
each provider listed, `bin/` gets a `claude`/`codex` shim (`.cmd` on Windows)
that runs `e2e/fake-provider.cjs <provider>`. The fake reads stdin, appends a
line to `$KALFA_E2E_DIR/calls-<provider>.log` and answers with the Nth entry
of the provider's list: it writes `write` relative to its working directory,
prints `stdout` and `stderr`, and exits with `exitCode`. A provider the
scenario does not list is not on PATH.

The environment was the same on both sides: `PATH` is `bin/`, git's directory
and node's directory, plus `%SystemRoot%\System32` on Windows, which also
keeps `SystemRoot`, `ComSpec`, `PATHEXT`, `TEMP` and `TMP`. `HOME` and
`USERPROFILE` are `home/`. `GIT_CONFIG_GLOBAL` is `gitconfig`, which sets the
identity, `commit.gpgsign=false` and `init.defaultBranch=main`. Also set:
`GIT_CONFIG_NOSYSTEM=1`, `GIT_AUTHOR_DATE` and `GIT_COMMITTER_DATE` of
`2026-01-01T00:00:00Z`, `TZ=UTC`, `NO_COLOR=1` and `KALFA_E2E_DIR=e2e/`.

`e2e/<name>/expected.json` is
`{steps: [{args, stdout, stderr, exitCode}], files: {path: content}, branches: [{name, subjects}], providerCalls: {provider: n}}`.
A collected path may contain `<RUN_ID>`, which stands for the run's directory
under `.kalfa/runs/`; there must then be exactly one. A collected file that was not written is an error.
Collected `.kalfa/**/*.json` files are compared as JSON values: they are
re-serialised with sorted keys before normalising, because Go writes fresh
run state in schema key order (ADR 0188).

Everything is normalised by `normalize` in the script and `Normalize` in
`internal/e2e/normalize.go`, which apply the same rules in the same order:

1. CRLF becomes LF.
2. The repository becomes `<REPO>` and the other temp directories `<TMP>`.
   Each spelling counts: as given, real path, 8.3 short form, with `/`, with
   `\`, JSON-escaped, and each of those lower-cased (`kalfa gc` prints its
   roots lower-cased on Windows; ADR 0284).
3. Separators of a path right under `<REPO>`/`<TMP>` become `/`.
4. ISO-8601 timestamps become `<TIME>`.
5. Run ids (`\d{8}-\d{6}`) become `<RUN_ID>`.
6. Durations (`12.3s`, `"durationMs": n`) become `<DURATION>`.
7. `"pid": n` becomes `"pid": <PID>`.
8. Shas (40 hex, or 7-12 hex word-bounded) become `<SHA>`.

`e2e/normalize-cases.json` holds one or more inputs per rule. The script
writes the JS normaliser's output to `e2e/normalize-expected.json`, and the Go
test checks `Normalize` against it.

`go test ./internal/e2e` builds `./cmd/kalfa` and needs node on PATH to run
the fake providers. Without node it fails, and it never skips.

## Paths

Every absolute path the code reports for an input file is replaced as a whole
by the literal `<PATH>`:

- the config file path in config errors;
- the plan file path in plan errors;
- both paths in `validate` output, so `config  <PATH>` and `plan    <PATH>`.

`ADR_DIR` in `adr/`'s `adrInstructions` text is not an absolute path and is
not replaced by `<PATH>`: it is written as `docs/adr` (ADR 0208).

No separator or file name follows the placeholder, so the goldens are the same
on Windows and POSIX. A Go test makes the same replacement, with the absolute
paths it resolved itself, before it compares. The script refuses to write a
golden that still contains the repository, the case directory or the temp
directory it created.

Paths stored inside input data are left alone. The `C:\work\…` strings in
`state/interrupted-run.state.json`, a copy of
`tests/fixtures/state/interrupted-run.state.json`, are an example of this.
They are data, and `rewritten` must reproduce them exactly.

## Numbers

`costUsd` and the costs in `rewritten` are JavaScript doubles printed by
`JSON.stringify`. For example, `3.3000000000000003` is the sum of
`v0-unstamped`'s task costs taken in record order, followed by the replans. To
match it, Go has to add the same values in the same order and print the
shortest round-trip form.
