# 0035. An attempt's deep link takes an optional artifact segment, and the browser picks each artifact's viewer from its path

- **Status:** superseded by 0048
- **Task:** P5
- **Reversal cost:** moderate

## Context
ADR 0033 fixed `#/history/<runId>/<taskId>/<attempt>` as the link into one attempt, but
P5 also needs links to one artifact of it: the Run view's "what needs you" evidence
(the diff of a task that changed protected tests, the decision of a blocked one), and
`decision.json`'s `evidence` list, which names gate logs and review files by path.
docs/PANEL.md asks for a viewer per artifact kind and says gate output (`gates/`,
`landing-gates/`, `setup/`) shows "each gate with pass/fail, duration, stdout and
stderr" — a group of files, not one. P2's `GET /api/runs/:runId` already labels each
file with a `kind`, but its vocabulary (`json` for every other JSON file, no notion of
a gate group, no second-opinion review file) does not match those viewers.

## Decision
- The attempt link gains an optional fourth segment: `#/history/<runId>/<taskId>/<attempt>/<file>`,
  where `<file>` is the path relative to the attempt directory (`diff.patch`,
  `gates/unit_tests.stdout.log`) or a gate folder name (`gates`, `landing-gates`,
  `setup`). `attemptHash(runId, taskId, attempt, file?)` builds it; with three
  arguments its output is exactly what ADR 0033 specified. A missing or unknown
  `<file>` opens the attempt's first artifact (decision, then diff, findings,
  reports, tool calls, gates, text).
- The viewer is chosen in the browser by `js/lib/artifacts.js` `artifactKind(path)`,
  which strips exactly the `artifacts/<task>/<n>/` prefix and then maps: a file under
  `gates/`, `landing-gates/` or `setup/` -> gate; `diff.patch` -> diff;
  `review.findings.json` and `review.second.findings.json` -> findings;
  `decision.json` -> decision; `*.md` -> markdown; `*.jsonl` -> tool calls;
  everything else -> plain text. The server's `kind` field is left as it is and unused
  by the UI.
- Gate files are folded into one entry per folder. Each gate's pass/fail, exit code
  and duration come from the attempt record's `gates` (joined on the file-safe name
  `ArtifactStore` gives the files) for `gates/` only; landing gates and setup show
  "Result not recorded", because no record carries their per-gate result.
- The Run view links a blocked task to its last attempt's `decision.json` and a task
  that changed protected paths to its last attempt's `diff.patch`.

## Consequences
Evidence links in `decision.json`, the Run view and a pasted URL all reopen the same
artifact. The classifier is pure and tested, so adding a viewer is one mapping line and
one builder. Two classifiers now exist (server `kindOf`, browser `artifactKind`); they
can drift, and only the browser's matters to what the operator sees. A task whose id
`safe()` rewrites (anything outside `A-Za-z0-9._-`) is still found, because the run
detail lists attempts per task and the link uses the task id, not the directory name.

## Alternatives considered
- Using the server's `kind`: would need a P2 change to the API's vocabulary for a
  UI-only concern, and still not express the gate grouping.
- Query-string state (`?file=`) or a separate `#/artifact/...` route: ADR 0033 already
  rejected query state, and a separate route would lose the attempt context the
  viewer needs (gate results, sibling artifacts).
