# Parity goldens

Inputs here are hand-written. The goldens next to them are what the
TypeScript implementation produces for those inputs. The Go port loads the
same inputs and must produce the same goldens (docs/GOPORT.md, "Parity tests").

## Regenerating

```sh
npm run parity
```

This runs `scripts/parity.mjs` through tsx, which imports the TypeScript
sources directly. It is deterministic, so running it twice leaves
`git status --porcelain testdata/parity` empty. Regenerate only after the
TypeScript behaviour changed on purpose, or after adding an input.

## The rule

**A Go difference is a failing Go test, never a regenerated golden.** A golden
may change only when the TypeScript behaviour changed, or when the golden is
wrong and an ADR in `docs/adr/` says why.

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

## Paths

Every absolute path the code reports for an input file is replaced as a whole
by the literal `<PATH>`:

- the config file path in config errors;
- the plan file path in plan errors;
- both paths in `validate` output, so `config  <PATH>` and `plan    <PATH>`.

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
