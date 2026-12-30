# Building user interfaces: Kalfa looks at what it built

> **Status: complete.** V1 to V5 are built and merged (PR #28). The user
> guide is [docs/GUIDE.md](GUIDE.md#screenshots-with-kalfa-snap).

Kalfa's quality comes from gates and a reviewer that reads the diff. For a
user interface that is not enough: a page can compile, pass every test and
still be unusable — panes stacked instead of side by side, text cut off, a
button off screen, a blank view after a runtime error. Nobody looks at the
rendered result until the morning, so a night of UI work is checked only by
whatever the tests happen to assert.

The first real case is the user's `usta` project, whose goals G8–G10 build a
Wails desktop shell with a Vite + React + TypeScript frontend: a review
studio, a diff view, a knowledge graph, dashboards. This spec makes that kind
of work as checkable as a Go package.

## Ground rules

- Go, no new module dependencies. Browser tooling comes from the machine or
  the project (Playwright, a Chromium-family browser); Kalfa drives it as a
  command, the way it drives `claude` and `codex`.
- Old configs and plans keep loading; every new key is optional and changes
  nothing when absent.
- Every new command has `--help`, a row in README's command table and the
  guide (`docs/GUIDE.md`), and tests. Tests never start a real browser: a
  stub script stands in for it, as stubs stand in for the agent CLIs.
- Screenshot and serve gates are heavy gates (ADR 0312): they take gate
  slots and machine admission like a test suite.

## V1. Gates can declare what they produce

A gate today is a command and its exit code; anything it writes is lost.

- New optional `outputs` on a gate: a list of globs relative to the task's
  worktree, for example `outputs: [".kalfa-shots/**/*.png"]`.
- After the gate runs (pass or fail), Kalfa copies every matching file into
  the attempt's artifacts under `gates/<gate>/outputs/`, keeping the relative
  path. Caps: 50 files and 20 MB per gate by default
  (`max_output_files`, `max_output_mb`); what is over the cap is skipped and
  listed in the gate result.
- A gate that passes but whose `outputs` matched nothing fails with
  `declared outputs missing: <globs>`: a screenshot step that silently
  produced nothing is not a pass.
- Output files are not committed. Kalfa deletes them from the worktree after
  copying them (they are build products, and a later `git add -A` must not
  pick them up).
- `kalfa status` and the panel list each attempt's outputs with their paths.

## V2. The reviewer looks at the screenshots

- A plan task may carry `visual`: a list of criteria about what the user
  sees, in the same checkable style as `acceptance`, for example "at
  1280x800 the review page shows the source, the draft and the diff side by
  side, none narrower than 300 px".
- When an attempt's gates produced image outputs (png, jpg, jpeg, webp), the
  review prompt lists them with the gate and the page each one shows (from
  the file name), and tells the reviewer to open them and check the task's
  `acceptance` and `visual` criteria against what is on screen, and to
  report what is visibly broken even when no criterion names it (overlap,
  clipping, unreadable contrast, an error overlay, an empty view).
- A claude reviewer reads the images with its Read tool; they are copied
  into a directory added to its `--add-dir`. A codex reviewer gets them with
  `codex exec --image <file>` (one flag per image, up to 10, the newest
  attempt's first) when the installed codex accepts that flag (`kalfa
  doctor` checks `codex exec --help`); otherwise the review prompt says the
  reviewer could not see the screenshots, and the attempt's report says so.
- A finding about a screenshot names the image as its `file`.
  `verify_review_claims` accepts a finding whose `file` is one of the
  attempt's outputs (it checks the file exists in the artifacts), instead of
  discarding it for not being in the git diff.
- A task with `visual` criteria and no image outputs is not reviewed blind:
  the review is told that no screenshots were produced, and `kalfa validate`
  warns about a plan whose tasks have `visual` criteria while no gate
  declares image outputs.

## V3. The builder looks at its own work

The reviewer seeing the page is the safety net; the builder seeing it while
it works is what makes the first attempt right.

- When any configured gate declares image outputs, the builder prompt says
  how to produce the screenshots itself (the gate's command, with `{port}`
  filled in, and the serve step of V4 described in one line), and asks it to
  open them with its Read tool and fix what it sees before finishing.
- New command `kalfa snap <url> [--out <file>] [--size <WxH>] [--wait-ms <n>]`:
  takes a screenshot with a Chromium-family browser found on the machine
  (Chrome, Edge, Chromium, Brave; `KALFA_BROWSER` overrides) in headless
  mode (`--headless=new --screenshot=<file> --window-size=<W,H>`), exits
  non-zero with the browser's stderr if the page did not load. It needs no
  project tooling, so a project without Playwright can still have a
  screenshot gate:

  ```yaml
  gates:
    - name: screens
      serve: { run: "npm run dev -- --port {port}", ready_url: "http://127.0.0.1:{port}/" }
      run: >-
        kalfa snap http://127.0.0.1:{port}/review --out .kalfa-shots/review.png &&
        kalfa snap http://127.0.0.1:{port}/graph  --out .kalfa-shots/graph.png
      outputs: [".kalfa-shots/*.png"]
  ```
- `kalfa doctor` reports which browser `kalfa snap` would use, or that none
  was found (a warning, not a failure, unless a gate uses `kalfa snap`).

## V4. Gates can run against a live server

- New optional `serve` on a gate: `run` (the command that starts the app),
  `ready_url` (polled until it answers with a status below 500),
  `ready_timeout_ms` (default 120000).
- Kalfa picks a free TCP port per gate run and substitutes `{port}` in
  `serve.run`, `serve.ready_url` and the gate's own `run`; it also sets
  `PORT` and `KALFA_PORT` in both environments. Parallel lanes therefore
  never fight over a port.
- The server runs in the gate's process group or job object (ADR 0311) and
  is killed when the gate ends, however it ends. Its output is kept as
  `gates/<gate>/serve.log` in the artifacts.
- A server that never becomes ready fails the gate with the last 50 lines
  of its output, which goes back to the builder like any gate failure.

## V5. Planning knows about the screen

- When gates declare image outputs, the planning prompt asks for `visual`
  criteria on every task that changes what a user sees, and to split UI work
  so each task leaves a page that renders.
- `kalfa init` detects a frontend (a `package.json` with vite, next,
  react-scripts, or a `wails.json`) and writes a commented screenshot gate
  into the template, using `kalfa snap` and the dev script it found.

## Tests

- A gate with `outputs`: files copied, caps applied, missing outputs fail a
  passing gate, the worktree is cleaned.
- `serve`: port substitution, readiness polling against a stub server, the
  server killed after the gate (also when the gate times out), the not-ready
  failure message.
- `kalfa snap` with a stub browser script on `PATH`: the arguments it is
  given, the failure path.
- Review: the image list in the prompt, claude `--add-dir` and codex
  `--image` arguments, `verify_review_claims` keeping a finding about an
  output.
- Plan: `visual` parses, is optional, reaches the builder and reviewer
  prompts; `kalfa validate` warns about `visual` without image outputs.

## Non-goals

- Pixel-diff regression testing against stored baselines. Projects that
  want it run it as an ordinary gate; this spec only makes its images
  visible.
- Driving the UI (clicks, forms). End-to-end tests stay the project's
  Playwright or Cypress suite, run as a gate; its screenshots and traces
  become reviewable through `outputs`.
