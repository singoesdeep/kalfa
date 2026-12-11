# 0283. End-to-end parity compares the Go binary with goldens the TypeScript CLI wrote through tsx

- **Status:** accepted
- **Task:** T18
- **Reversal cost:** moderate

## Context
The Go port needs a suite that runs the same scripted scenarios through the
TypeScript CLI and the Go binary and compares what they print, the files they
leave and the branches they make (docs/GOPORT.md, "Parity tests" and G5).
The CI `go` job has node but never runs `npm ci` or builds `dist/`, so it
cannot run the TypeScript CLI at test time. Several details the task left
open, or got wrong, also had to be settled:

- Kalfa prints platform paths (`<REPO>\kalfa.yaml` on Windows), but one
  golden must serve Windows and Linux.
- The task names `.kalfa/runs/<RUN_ID>/state.json`. After a single run that
  file does not exist: `StateStore` writes `.kalfa/state.json` and copies it
  to `runs/<id>/state.json` only when a later run replaces it
  (`src/state/store.ts`).
- A state record Go creates is written in schema key order, the
  TypeScript's in insertion order. ADR 0188 accepted this and said parity
  tests of freshly created state must compare JSON values, not text.
- The task's normalisation rules do not mention `"durationMs": n`, which
  `state.json` and `status --json` carry and which changes every run.
- `git init` names the first branch after the machine's `init.defaultBranch`.

## Decision
- **Goldens, not live comparison.** `scripts/e2e-parity.mjs`, run as
  `node --import tsx scripts/e2e-parity.mjs`, runs each
  `testdata/parity/e2e/<name>/scenario.json` through
  `node --import <tsx> src/cli/main.ts`, the source `dist/cli/main.js` is built
  from, with no build step. `<tsx>` is `import.meta.resolve('tsx')`, because
  the scenario repository has no `node_modules` of its own to resolve it
  from. The script writes `expected.json` next to each scenario.
  `internal/e2e` (`go test ./internal/e2e`) builds `./cmd/kalfa` once, runs
  the same scenarios through it and compares field by field. `package.json`
  is unchanged.
- **Fake providers.** `testdata/parity/e2e/fake-provider.cjs` answers the Nth
  call of a provider with the Nth entry of `$KALFA_E2E_DIR/<provider>.json`
  (`{stdout, stderr, exitCode, write}`), after it reads stdin to the end and
  appends a line to `calls-<provider>.log`. A shim (`claude.cmd` on Windows,
  an executable `claude` script elsewhere) is written only for the providers
  the scenario lists, so a scenario with no `codex` key has no codex on PATH.
- **Environment, identical on both sides.** PATH is the fake bin directory,
  then the directories of git and node. On Windows it adds
  `%SystemRoot%\System32` and keeps `SystemRoot`, `ComSpec`, `PATHEXT`,
  `TEMP` and `TMP`. `HOME` and `USERPROFILE` are a temp directory, and
  `GIT_CONFIG_GLOBAL` names a temp file. That file sets `user.name`,
  `user.email`, `commit.gpgsign=false` and also `init.defaultBranch=main`.
  `GIT_CONFIG_NOSYSTEM=1`, both git dates `2026-01-01T00:00:00Z`, `TZ=UTC`,
  `NO_COLOR=1` and `KALFA_E2E_DIR` are set.
- **Layout.** Each scenario gets a temp root holding `repo/`, `bin/`, `e2e/`,
  `home/` and `gitconfig`. The repository is `git init`, then the scenario's
  files, then one commit named `initial` when `commit` is true.
- **Collection.** `steps` are `{args, stdout, stderr, exitCode}`.
  `files` map each collected path, as the scenario spells it, to normalised
  content. A collected file that was not written is an error on both sides,
  never a `null` golden. `branches` lists `refs/heads` sorted by name, each
  with `git log --format=%s` subjects. `providerCalls` counts each listed
  provider's calls. run-happy collects `.kalfa/state.json`, the file that
  exists, not the archive path the task named.
- **Normalisation**, `normalize` in the script and `Normalize` in
  `internal/e2e/normalize.go`, in this order:
  1. CRLF becomes LF.
  2. Every spelling of the repository becomes `<REPO>` and of the other temp
     directories (the scenario root, the OS temp directory) `<TMP>`,
     longest first. Spellings are the path as given, its real path and its
     8.3 short form, each with `/`, with `\` and JSON-escaped.
  3. The separators of a path directly under `<REPO>` or `<TMP>` become `/`.
     This is the one addition to the task's rules, and it is what makes a
     golden platform-neutral.
  4. ISO-8601 timestamps become `<TIME>`.
  5. Run ids (`\d{8}-\d{6}`) become `<RUN_ID>`.
  6. Durations become `<DURATION>`: `12.3s` as run prose and the renderer
     print them, and the value of `"durationMs"`.
  7. The value of `"pid"` becomes `<PID>`.
  8. 40-hex and 7-12-hex word-bounded runs become `<SHA>`.
- **JSON values.** A collected file under `.kalfa/` ending in `.json` is
  parsed and written again with sorted keys, indented by two spaces, before
  it is normalised (`canonicalJson` and `CanonicalJSON`). This follows ADR
  0188. Every other file and every stdout is compared as text.
- **The normalisers are checked against each other.**
  `testdata/parity/e2e/normalize-cases.json` holds one or more synthetic
  inputs per rule. The script writes the JS output to
  `normalize-expected.json`, and a Go test compares `Normalize` against it
  case by case. Separate Go table tests cover each rule.
- **No node is a failure.** The Go test looks node up on PATH and fails with
  a message saying what to install. It never skips.

## Consequences
- The Go job needs only node on PATH. It needs no `npm ci` and no build,
  because the TypeScript side has already run when the golden was committed.
- A TypeScript change that alters a scenario's output needs a regeneration.
  As elsewhere in `testdata/parity`, a Go difference is a failing test, never
  a regenerated golden.
- The goldens were generated on Windows and must match on Linux. That holds
  only while the TypeScript prints the same text on both, apart from what
  rules 2 and 3 remove.
- The SHA rule matches any 7-12 digit number. `timeout_ms: 1800000` in the
  collected `kalfa.yaml` is therefore `timeout_ms: <SHA>` in the golden, so
  that value is not checked. Tightening the rule to need a letter would make
  an all-digit abbreviated sha flaky instead.
- Key order of `.kalfa/` JSON files is not checked by this suite. The
  `testdata/parity/state` goldens still check it for records read back.
- `"durationMs"` values are masked wherever they appear, including the
  per-gate ones. Other `*Ms` fields are not, because none in these scenarios
  reads the clock.
- The PATH holds git's and node's directories. If either directory also
  holds a real `codex` or `claude` (an nvm or `/usr/local/bin` install), the
  fake one still wins for listed providers, because the fake bin directory
  comes first. An unlisted provider, though, can then be found, and
  init-validate would see codex. CI's directories hold neither.
- Each scenario costs a few seconds of real processes. Scenarios belong in
  this suite only when unit-level parity cannot cover them.

## Alternatives considered
- **Live comparison, running the TypeScript CLI from the Go test.** This
  needs `npm ci` in the Go job (and a build, or tsx), which doubles the
  job's dependencies. It also makes every Go test run pay for both
  implementations.
- **Running `dist/cli/main.js`.** It needs `npm run build` before
  generating, and a stale `dist` would produce goldens for code that is not
  in the tree.
- **Fixing the Go store to write insertion order.** ADR 0188 rejected this,
  because the order depends on the sequence of `setRunMeta` calls and does
  not survive a resume.
- **Leaving `\` in the goldens and translating in Go on Linux.** That would
  make the golden depend on the generating platform, so two developers would
  regenerate different files.
- **Collecting `.kalfa/runs/<RUN_ID>/state.json` as the task said.** The file
  does not exist after one run, and the golden would have been empty.
