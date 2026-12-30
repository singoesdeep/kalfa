# Kalfa panel: a local web interface

`kalfa panel` starts a small HTTP server on this machine and prints a URL. The page it
serves lets the operator do everything the CLI does — run any command, watch its output
as it happens, follow a live run, and read everything a run wrote down about itself —
without typing commands. Every task in `kalfa.plan.json` points back to a section here.

The panel is a second front end to the same code. It adds no new run behaviour, no new
state, and no new config keys.

## Ground rules for every task

- **No new dependencies, no bundler, no framework.** `package.json` `dependencies` and
  `devDependencies` do not change. The server is `node:http`. The UI is hand-written
  HTML, CSS and browser-native ES modules. `npm ci` and the three gates stay as they are.
- **Nothing leaves the machine.** The page makes no request to any other host: no CDN,
  no web fonts, no analytics. Fonts are system font stacks.
- **Compatibility.** Run state, plans and configs load exactly as before. Do not bump
  `schemaVersion`. No new keys in `kalfa.yaml`. The panel reads `.kalfa/`; the only
  things it writes there are log files under `.kalfa/panel/`.
- **No real side effects in tests.** Tests use temp directories and servers on port 0
  bound to 127.0.0.1. No test may start, resume or stop a real kalfa run, call an agent,
  or read or write a real `.kalfa/` outside a temp dir. Process spawning goes through an
  injectable seam so tests substitute a fake, or spawn only `process.execPath -e "..."`
  scripts they wrote themselves.
- **Both platforms.** CI runs on Ubuntu and Windows. Every test must pass on both. Never
  build a path by string concatenation with `/`.
- **Paths.** Relative imports in `src/**/*.ts` end in `.js`.
- **Existing tests.** Never weaken or delete an existing assertion. If a new command
  makes an existing expectation wrong (for example a test that lists every CLI command),
  update that expectation in the same task and say why in the report.
- **Scope.** Do what the section says. A risk you see outside it goes in your report,
  not in the code.
- **Decisions.** Where this document leaves a choice open, make it and record an ADR in
  `docs/adr/`, as the autonomy contract says.

## P1. Server, security, asset pipeline, the `panel` command

### Layout

```
src/panel/server.ts     createPanelServer(opts) -> { listen(), close(), url }
src/panel/security.ts   token, Host and Origin checks, safe path resolution
src/panel/sse.ts        server-sent events helper
src/panel/app.ts        composes the route modules into one route table
src/panel/data.ts       read-only API routes        (P1 writes a stub; P2 fills it)
src/panel/jobs.ts       command and job API routes  (P1 writes a stub; P3 fills it)
src/panel/ui/           static files: index.html, css/, js/   (P1 writes a minimal shell)
scripts/copy-panel-assets.mjs
```

A route module exports one function, `routes(ctx: PanelContext): Route[]`. `PanelContext`
carries at least `cwd`, `stateDir`, and the injectable seams (spawner, clock). `app.ts`
imports the route modules by name and concatenates them, so P2 and P3 each edit only
their own module. The stubs P1 writes return `[]`.

### The command

```
kalfa panel [--port <n>]
```

- Default port 4517. `--port 0` picks a free port. A port in use fails with a message
  naming the port and suggesting `--port`.
- On start it prints the URL including the token, e.g.
  `kalfa panel  http://127.0.0.1:4517/?token=<token>` and a line saying Ctrl-C stops the
  panel and does not stop a run. It does not open a browser.
- Ctrl-C closes the server and exits 0. A run started from the panel keeps running.
- It refuses to start outside a git repository, with the same wording the other commands use.

### Static assets

The build is bare `tsc`, which copies no non-TS files, and `package.json` `files` is
`["dist"]`. So:

- `npm run build` becomes `tsc -p tsconfig.json && node scripts/copy-panel-assets.mjs`,
  which copies `src/panel/ui/` to `dist/panel/ui/` (removing stale files there first).
- The server resolves the UI directory relative to its own module (`import.meta.url`),
  so the same code serves `src/panel/ui` under tsx and vitest and `dist/panel/ui` when
  built.
- Static serving: only files inside the UI directory, correct `Content-Type` for
  `.html .css .js .svg .json`, `Cache-Control: no-store`, 404 for anything else, and
  path traversal (`..`, encoded or not, absolute paths, backslashes) answered with 404.

### Security

A server that can start commands on this machine is a remote-code-execution hole unless
all of these hold. Each is tested.

1. **Loopback only.** The server listens on `127.0.0.1`. There is no option to change that.
2. **Per-launch token.** A random token (at least 128 bits from `node:crypto`) is created
   at start. Every `/api/*` request must carry it: the page reads it from the URL once,
   keeps it in memory (not localStorage), removes it from the address bar with
   `history.replaceState`, and sends it as the `x-kalfa-token` header. Because
   `EventSource` cannot send headers, SSE endpoints also accept `?token=`. Comparison is
   constant-time. Missing or wrong token: 401. Static files need no token.
3. **Host check.** A request whose `Host` header is not `127.0.0.1:<port>` or
   `localhost:<port>` gets 403. This defeats DNS rebinding.
4. **Origin check.** A request with an `Origin` header that is not the panel's own origin
   gets 403. State-changing requests must be `POST` with `content-type: application/json`.
5. **No shell, no free-form command.** See P3: the client names a command id and typed
   option values; the server builds argv from an allow-list.
6. **Headers on every response:** `Content-Security-Policy: default-src 'self'; img-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'`,
   `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`.
   The UI therefore has no inline `<script>`, no inline `style=""` attributes set from
   HTML, and no `eval`.
7. **Request bodies** over 1 MB are refused with 413. Malformed JSON is 400.

Errors from `/api/*` are JSON: `{ "error": { "code": "...", "message": "..." } }`.

### What P1's UI shell is

One `index.html` that loads one stylesheet and one module, shows the product name, and
proves the token handshake by calling `GET /api/ping` (which P1 implements, returning
`{ ok: true, version, cwd }`). P4 replaces the shell's content.

## P2. Read API

Everything here is `GET`, reads local files, calls no agent and spends nothing. Reuse the
existing functions rather than re-deriving: `readRunRecord`, `loadPlan`, `loadConfig`,
`isRunLive`, `readLock`, `ancestorCost`, `topoOrder`, `analyseDeps`, `formatWaves`,
`readLedger`, `roundTrend`, `runDoctor`, `JournalTail`, `describe`, `AUTONOMY_CONTRACT`.
A file that is missing is not an error: the route answers 200 with the field `null` (or
an empty list) so the UI can show an empty state. A file that exists but cannot be
parsed is reported in the response as `{ problem: "<message>" }` for that field, never
as a 500.

| Route | Returns |
|---|---|
| `GET /api/overview` | the current run record, whether it is live, the lock, the plan joined to task states, counts, cost and its estimated flag, chain cost, worktree path and branch, repo name, current git branch and HEAD |
| `GET /api/plan` | the plan, execution order, per-task blast radius, dependency warnings, parallel waves; or the validation error |
| `GET /api/config` | the parsed config, its path, and the raw `kalfa.yaml` text |
| `GET /api/doctor` | the `DoctorReport` (this one spawns the CLI probes `kalfa doctor` runs: versions and, for a codex agent, its help and feature list; nothing else) |
| `GET /api/contract` | the autonomy contract text |
| `GET /api/runs` | every directory under `.kalfa/runs/`, newest first, each with what its own state file says: goal, counts, cost, started/finished, branch, parent run |
| `GET /api/runs/:runId` | that run's tasks and, per task, its attempts with the list of artifact files (relative path, size, kind) |
| `GET /api/runs/:runId/artifact?path=<rel>` | one artifact file as text, with `truncated: true` and the total size when it is over 2 MB (send the first 2 MB) |
| `GET /api/runs/:runId/product?task=<id>&path=<path>` | one file a non-build task made, as bytes from the task's commit; only a path in its recorded `products`, 10 MB at most (ADR 0351) |
| `GET /api/journal?runId=&after=` | journal events for a run, each with the one-line description `describe` gives it |
| `GET /api/journal/stream?token=` | SSE: new journal events as they are appended, each with its description; a comment line every 15 s as keep-alive |
| `GET /api/findings` | the ledger, the round trend, and the list of `docs/review/*.md` |
| `GET /api/docs` | the list of operator documents that exist: ADRs in `docs/adr/`, `docs/SPEC.md`, `docs/PRD.md`, `docs/review/*.md`, and `TASKS.md`, `BLOCKED.md`, `docs/adr/*.md` in the current run's worktree |
| `GET /api/docs/file?root=<repo|worktree>&path=<rel>` | one of those documents as text |

Rules:

- `:runId`, `path` and every other client-supplied value is validated. A run id must match
  an existing directory name under `.kalfa/runs/`. A path must resolve, after
  `realpath`, inside the directory it is relative to; anything else is 404. The docs
  route serves only files that `GET /api/docs` would list.
- Artifacts are already redacted when written; the panel does not un-redact or read
  anything outside the roots above. It never serves `.env`, the lock file's contents
  beyond pid and start time, or arbitrary repository files.
- The SSE stream must stop its file watcher or timer when the client disconnects, and
  when the server closes. A test asserts no timer is left (the server's `close()`
  resolves and the process could exit).

## P3. Commands and jobs

### The catalog

`src/panel/commands.ts` exports a catalog: one entry per CLI command, describing its
options as data (id, flag, kind: boolean | string | number | enum, default, help text,
whether it is dangerous). The catalog covers every command and every option in
`src/cli/main.ts`:

`doctor`, `init`, `spec`, `plan`, `validate`, `run` (including `--dry-run`, `--run-id`,
`--new`, `--force`, `--verbose`, `--no-artifacts`), `status`, `followup`, `stop`,
`contract`.

A test compares the catalog with the commander program's own commands and options, so a
command or option added to the CLI later without a catalog entry fails the suite. To make
that possible, export the commander `program` (or a `buildProgram()` function) from a
module that does not parse `process.argv` on import; `main.ts` stays the entry point.
Options that make no sense in the panel are listed explicitly as excluded with the
reason — `status --watch` and `run --jsonl` (the panel has its own live view) — and the
test knows about them.

`buildArgv(commandId, values)` turns typed values into an argv array. It rejects unknown
commands, unknown options, wrong types, numbers out of range, and string values that
start with `-` (so a value can never be read as a flag). Free text (the `spec`/`plan`
goal) is passed as a single argv element after `--`.

### Jobs

A job is one spawned CLI invocation. `src/panel/jobs.ts`:

- Spawns the same CLI that is running the panel: `process.execPath`, then
  `process.execArgv`, then the CLI entry path, then the argv from `buildArgv`. `cwd` is
  the panel's cwd. `shell` is never true. `windowsHide: true`.
- Keeps, per job: id, command id, argv (for display), start and end time, exit code,
  and its combined stdout/stderr as an ordered list of chunks tagged with the stream.
  Output per job is capped (4 MB; older chunks dropped, and the job says so). The 50
  most recently finished jobs are kept in memory; nothing is persisted.
- `POST /api/jobs` `{ command, values, confirm? }` -> 201 with the job.
- `GET /api/jobs`, `GET /api/jobs/:id` (with output so far).
- `GET /api/jobs/:id/stream?token=` SSE: replays output so far, then follows; ends with
  an `exit` event.
  A client that leaves more than 8 MB of live output unread is disconnected, so it can
  reconnect and replay what the job still keeps (docs/adr/0040).
- Once the panel starts shutting down, `POST /api/jobs` answers 503 `shutting_down` and
  starts nothing (docs/adr/0041).
- `POST /api/jobs/:id/input` `{ text }` writes a line to the job's stdin, for the
  `spec` and `plan` interview. If the interview cannot work over a pipe (verify this
  against `askQuestions`), the catalog forces `--no-interview` for both instead, and an
  ADR says why.
- `POST /api/jobs/:id/cancel` ends the job's process tree with the existing `killTree`.
- **Dangerous actions** — `run` (unless `--dry-run`), `stop`, and anything with `--force`
  or `--new` — are refused with 409 unless the body has `confirm: true`. The UI asks
  first; the server does not trust the UI to have asked.
- **Only one mutating job at a time.** While a job for `run`, `spec`, `plan`, `init` or
  `followup` is active, another of those is refused with 409 and a message naming the
  active job.

### Starting a run

`kalfa run` must outlive the panel. A `run` job (not `--dry-run`) is therefore spawned
detached, with stdout and stderr appended to `.kalfa/panel/run-<timestamp>.log`, and
unref'd; the job records the log path and the pid, and its stream tails that file. When
the panel restarts it does not know about that job any more, and does not need to: the
live view (P2's overview and journal stream) is built on the state file, the lock and
the journal, which is how `kalfa status` knows too.

`stop` is a normal job that runs `kalfa stop`.

## P4. The interface: design system, shell, the live and command views

### Who it is for and what it should feel like

The operator is a developer who starts a build and goes to bed, and comes back in the
morning to find out what happened. The two moments that matter are **"is it still going,
and is it going well?"** and **"it finished — what needs me?"**. The first screen answers
both without a click.

Kalfa is Turkish for a journeyman: the worker trusted to run the workshop while the
master is away. That is the product's character — trusted, exact, unhurried — and it is
context for your judgement, not a theme to dress the screen in. This is a working tool:
it must read at once as a well-made product of its category (a build and CI console), and
be more distinctive than the category's default, through type, palette, density and one
signature move, never through costume.

### The design skill

The Impeccable design skill is vendored at `.claude/skills/impeccable/`. Use it. Its
launcher scripts are deliberately absent (see `VENDORED.md` there): do not look for,
download or run them. Take the "Launcher unavailable" path in its SKILL.md and read, in
this order, before writing any CSS:

1. `SKILL.md` — this surface's mode is **Operate**.
2. `reference/new-work.md` and `reference/new-work-world.md` — there is no visual
   authority yet, so you are creating the world.
3. `reference/mode-operate.md` and `reference/operate.md`.
4. `reference/craft-floor.md`, immediately before the first UI edit.
5. As needed while building: `layout.md`, `typeset.md`, `colorize.md`, `onboard.md`
   (empty states), `harden.md`, `adapt.md`, `clarify.md`, `polish.md`, `audit.md`.

The skill expects to ask a person questions, roll concepts with a script and show a
decision page. None of that is available: you are unattended. Do the thinking those steps
exist for — derive several materially different directions from the task and the
operator, pick one on its merits against the skill's own self-checks, and reject the
ones the skill's calibration section says are the predictable AI looks — and then write
the decision down in **`docs/PANEL-DESIGN.md`**: the use scene that decided light or dark
as the default, the colour strategy and the palette with each colour's job, the type
choices, the density, the signature move and where it lives, and the component
vocabulary. The next task builds six more views from that document, so it must be
specific enough to keep them in the same world. This document stands in for the skill's
PRODUCT.md and DESIGN.md; do not create those two files.

Where the skill and the lists below disagree on a matter of taste, the skill wins. The
technical rules are not taste and always hold: no network requests (so no downloaded or
self-hosted web fonts — the skill allows system stacks on Operate surfaces), the
Content-Security-Policy, the ban on `innerHTML` and its relatives, no new dependencies,
and state never carried by colour alone.

**Do**

- One stylesheet of design tokens (CSS custom properties): colour in OKLCH, a spacing
  scale on a 4px base, a type scale with at most five sizes, radii, one shadow or none.
  Every other rule uses the tokens; no raw colour or pixel literal outside the token file
  (a test greps for this — hairline `1px` borders and `0` excepted).
- Light and dark themes from the same tokens, following `prefers-color-scheme`, with a
  switch that overrides it for the session.
- Neutrals tinted toward the palette's hue, never pure grey, pure black or pure white.
  Colour does real jobs — the shell, state, selection, the live indicator, the primary
  action — rather than one accent scattered over a grey screen.
- Two type families from system stacks: a UI sans stack and a monospace stack. Monospace
  only for output, code, ids, hashes, paths and numbers in tables (with
  `font-variant-numeric: tabular-nums`).
- State is never carried by colour alone: every status (pending, running, done, blocked,
  skipped, failed, live, stale) has a text label and a distinct icon as well. Icons are
  one authored SVG set in a single stroke weight, created as DOM nodes or served as a
  static SVG sprite — not Unicode glyphs or emoji.
- The browser's own surfaces are themed from the palette: text selection, caret,
  scrollbars, focus rings, underline offset.
- Hierarchy through size, weight and space before colour and borders. Left-aligned text.
  Line length of prose capped near 70 characters.
- Every interactive element is a real `button`, `a`, `input`, `select` or `details`,
  reachable by keyboard, with a visible `:focus-visible` ring. Text contrast at least
  WCAG AA in both themes.
- Motion only to explain a change of state, 200ms or less, and none under
  `prefers-reduced-motion: reduce`.
- Works from 360px to wide screens: the navigation collapses, tables scroll inside
  their own container, the page never scrolls sideways.
- Empty, loading and error states are designed, with a sentence that says what to do
  next (for example, no run yet: how to start one).

**Do not**

- No gradients on text, no glassmorphism or backdrop blur, no glow, no neon-on-black, no
  purple-to-blue gradient, no decorative illustrations or emoji as icons.
- No costume: no terminal pastiche, no ruled ledger paper standing in for a table, no
  monospace used to look technical. No eyebrow labels above headings. No coloured bar
  down one side of a box.
- No cards nested in cards. A card only when the content is one discrete thing.
- No modals except the confirmation for a dangerous action, which is a native `<dialog>`.
- No dashboards of large rounded number tiles. Numbers sit next to what they describe.
- No `innerHTML`, `outerHTML`, `insertAdjacentHTML` or `document.write` anywhere in
  `src/panel/ui/` (a test greps for this). Everything read from a file, a job or the
  journal reaches the page through `textContent` or DOM node creation, because that
  content is written by agents and by the repositories they work on.

### Structure

```
src/panel/ui/index.html
src/panel/ui/css/tokens.css  base.css  components.css  views.css
src/panel/ui/js/main.js      entry: token handshake, router, theme
src/panel/ui/js/api.js       fetch + SSE wrapper that adds the token and parses errors
src/panel/ui/js/dom.js       small element-builder helpers (no framework)
src/panel/ui/js/lib/*.js     pure logic with no DOM access, unit-tested
src/panel/ui/js/views/*.js   one module per view
```

Hash routing (`#/run`, `#/commands`, ...), so a reload stays on the view.

### The shell

A persistent navigation with the views (Run, Commands, History, Plan, Findings,
Documents, Doctor, Config), the repository name and branch, a run indicator visible from
every view (no run / live with elapsed time / finished / needs you / died), and the theme
switch. If the API answers 401 the shell says the token is missing or stale and tells
the operator to open the URL `kalfa panel` printed.

### View: Run (the first screen)

Built on `/api/overview` and the journal stream.

- The goal, run id, branch, worktree path, started, elapsed, cost so far (marked `~`
  when estimated, with the chain total when there is one).
- The task board: every task in execution order with its state, attempt count, cost,
  commit hash when landed, its dependencies, and the tasks-modified-tests flag. A running
  task shows the phase it is in (builder, gates, review, landing), taken from journal
  events. Selecting a task shows its title, details, acceptance criteria and its
  attempts, each linking into History.
- The live feed: journal events as one-line descriptions, newest at the bottom, sticking
  to the bottom unless the operator has scrolled up (then a "jump to latest" control).
- What needs you: blocked tasks with their reason, tasks that modified protected paths,
  and whether BLOCKED.md exists, each linking to the evidence.
- Actions: Start run, Resume (when the last run is unfinished), Stop (when live),
  Dry run. Start, Resume and Stop go through the confirmation dialog, which states
  exactly what will happen and, for Start, the configured cost ceilings.
- When there is no run: an empty state that offers Doctor, Validate and Start.

### View: Commands

Every catalog command, rendered from the catalog (the view has no per-command code): its
description, a form with one control per option, the exact command line that will run
shown as it is built, and Run. Dangerous commands go through the confirmation dialog.
Beside it, the console: the selected job's output, stdout and stderr distinguishable,
streaming, with exit code and duration when it ends, a Cancel control while it runs, an
input line when the job accepts stdin, copy-output and wrap toggles. A job list shows
this session's jobs with their status; selecting one shows its output. ANSI colour
sequences in output are either rendered through token colours or stripped — never shown
raw. The pure parser for that lives in `js/lib/` and is tested.

## P5. The interface: the reading views

All built on P2's routes and on the components P4 made, in the world
`docs/PANEL-DESIGN.md` records. Read that document and the vendored Impeccable skill
(as P4 'The design skill' describes) first; this is an extension of an established
surface, so inherit its world — no new direction, no second visual language. No new
tokens unless a view needs one, and then it goes in `tokens.css` and in
`docs/PANEL-DESIGN.md`.

- **History.** Every run, newest first: goal, when, counts by state, cost, branch, and
  its parent when it is a follow-up. A run opens to its tasks and attempts. An attempt
  shows its artifacts with a viewer chosen by kind:
  - `diff.patch`: a unified diff viewer — files listed with their +/- counts, hunks with
    added and removed lines marked by a gutter sign as well as colour, line numbers.
  - `builder.report.md` and other markdown: rendered (see Markdown below).
  - `*.jsonl` (tool calls): one row per entry with tool name and a one-line summary,
    expandable to the JSON.
  - `review.findings.json`: findings grouped by severity with file, line, the claim and
    the suggestion; `decision.json`: what was decided and why.
  - gate output (`gates/`, `landing-gates/`, `setup/`): each gate with pass/fail, duration
    when known, stdout and stderr.
  - anything else: plain text. A truncated file says so and gives its full size.
- **Plan.** Goal, tasks in execution order with dependencies, files and acceptance
  criteria, the parallel waves, the blast radius of each task, dependency warnings. A
  validation error is shown as the error it is. Read-only.
- **Findings.** The ledger as a table filterable by status (open, fixed, rejected) and
  severity, each entry with its file and line, the regression test or ADR that closed it,
  and the round it came from; the round trend; links to the review documents.
- **Documents.** ADRs (number, title, status when present), SPEC, PRD, review documents,
  and the current worktree's TASKS.md and BLOCKED.md, each rendered.
- **Doctor.** The report as a list of checks with status, detail and remedy; a re-run
  control; the overall verdict first.
- **Config.** The effective configuration grouped as agents, gates, policy (cost
  ceilings, parallelism, denied commands collapsed by default), observability, notify,
  isolation, pricing; the raw YAML available under a disclosure; the autonomy contract.
  Read-only.

**Markdown.** A small renderer in `js/lib/markdown.js` that turns markdown into a plain
data tree (headings, paragraphs, lists, fenced code, inline code, emphasis, tables,
blockquotes, links), and a DOM builder that turns the tree into nodes. Raw HTML in the
source is shown as text. Links: only `http:`, `https:` and relative paths; external ones
get `rel="noopener noreferrer"` and `target="_blank"`; anything else (`javascript:`,
`data:`) is rendered as plain text. The parser is pure and tested, including those
link cases.

## P6. Documentation

- README: a section "The panel" after "Watching a run you are not sitting in front of",
  covering what it is, how to start it, what each view shows, the security model in
  plain terms (loopback only, per-launch token, allow-listed commands, what it will not
  do), and that closing the panel does not stop a run. Add `kalfa panel` to the command
  table. Add the panel to "Known limitations" where honest: no authentication beyond the
  token, single user, not for exposure on a network, job history is in memory.
- The agent skill template in `src/config/templates.ts`: one short paragraph telling an
  agent that the panel exists for the human and that the agent should keep using the
  CLI itself.
- `kalfa init`'s closing text is unchanged.

## Non-goals

- Editing the plan, the config or any file from the panel.
- Authentication beyond the per-launch token; multiple users; TLS; listening on anything
  but loopback.
- Persisting job history across panel restarts.
- Opening a browser automatically.
- A panel for more than one repository at a time.
- Any change to how runs, gates, reviews or state work.
