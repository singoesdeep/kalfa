# Beyond tests: work Kalfa checks without a test suite

> **Status: partly built.** B1, B2, B3 and B5 are merged (PR #28); see
> [docs/GUIDE.md](GUIDE.md#tasks-whose-product-is-not-code). Not built yet:
> B4, the deterministic checks for assets (an image opens, has its size, is
> not blank), and B6, `kalfa plan` and `kalfa spec` writing
> non-build tasks with criteria for the capabilities the agents have.

Kalfa grew up on one idea: a task is done when its gates pass and a second
model finds nothing wrong in the diff. That idea fits code. It does not fit
most of what a user wants an assistant to make while they are away:

- a researched answer to a question (which library, what an API really does);
- a generated image (an icon, an illustration, a mascot variant);
- a user interface someone has to look at to judge;
- a document, a plan, a design.

None of these has a test that says "correct". A user who wants them today
needs a second tool. This spec makes them first-class Kalfa tasks instead,
checked the strongest way each allows, and labelled honestly where that is
weaker than a test.

`docs/VISUAL.md` (screenshots, `kalfa snap`, serve gates) and
`docs/RESEARCH.md` (research tasks, sources, the citation gate) are two
instances of the model below and are read together with it. Where this spec
and those two differ, this one wins: in particular R1's `kind` and R2's
`agents.researcher` become cases of B1 and B2, and V2's `visual` criteria
become the `criteria` of B3.

## Ground rules

- Old configs and plans keep loading. A task with no `kind` is a `build`
  task and runs exactly as today.
- Go, no new module dependencies beyond what VISUAL and RESEARCH allow.
  Image decoding uses the standard library (`image/png`, `image/jpeg`,
  `image/gif`; webp only by header).
- Every capability is probed, not assumed: a plan that needs something no
  configured agent can do fails at `kalfa validate`, never at 3 a.m.
- Tests never reach a network, a browser or an image model: stub scripts
  stand in for every CLI, as they already do for `claude` and `codex`.
- Documentation goes in `docs/GUIDE.md`; the README gets at most one line
  per feature.

## B1. Task kinds

A plan task may set `kind`. Each kind fixes four things: where its product
goes, which agent capabilities it needs, which built-in checks run on it,
and how it is reviewed.

| kind | product | needs | built-in checks | review |
|---|---|---|---|---|
| `build` (default) | code in the repository | — | the project's gates | diff review, as today |
| `research` | `docs/research/<id>-<slug>.md` | `web` | citation gate (RESEARCH R4) | against the source snapshots |
| `asset` | files under `output` (default `assets/generated/<id>/`) | `image_gen` for images | asset checks (B4) | criteria review, looking at the files |
| `design` | a page or component plus its screenshots | `see` for the reviewer | renders, screenshots (VISUAL V1, V3) | criteria review, looking at the screenshots |
| `document` | one markdown file, `output` | — | exists, not empty, headings the task names | criteria review |

- `output` is a repository path (a file, or a directory for `asset`); the
  task's product must land there and nothing outside it is committed for
  that task. `kalfa validate` rejects an `output` outside the repository.
- A task of any kind may still list ordinary gates; they run as well.
- Build tasks can depend on any kind. A dependent task's prompt lists its
  dependencies' products as required reading (images by path, so a builder
  that can see opens them).

## B2. What agents can do

Each configured agent gets a set of capabilities:

- `see`: can open an image file it is given and describe it. claude: yes
  (its Read tool reads images). codex: yes when the installed CLI has
  `--image` or the `view_image` feature.
- `web`: can search and fetch pages (RESEARCH R2's tool rules apply).
- `image_gen`: can write a raster image file. codex: yes when
  `codex features list` shows `image_generation` enabled. This was checked
  on 2026-12-25 with codex-cli 0.172.0, `--sandbox workspace-write`: a
  512x512 PNG landed in the working directory. claude: no.
- `command` provider (new): any other generator, such as a local diffusion
  model or another vendor's image CLI, is an agent with `provider: command`,
  a `command` template (`{prompt_file}`, `{output_dir}`, `{width}`,
  `{height}`) and the capabilities the user declares for it. Kalfa runs it as a gate-like
  command with a timeout, inside the job object, with no shell interpolation
  of the prompt (the prompt goes in a file).

`agents.<role>.capabilities` may narrow what Kalfa detects but never widen
it past a failed probe. `kalfa doctor` prints each agent's capabilities and
how each was established (`probed`, `declared`, `not available`).

Routing: a task names no agent. Kalfa picks the builder for `build`,
`document` and `design`; the researcher for `research`; for `asset`, the
first of `agents.artist`, the builder, and the reviewer's vendor that has
`image_gen`. The chosen agent is journalled on the attempt.

## B3. Criteria instead of tests

A non-`build` task carries `criteria`: checkable statements about the
product, in the style of `acceptance` ("the icon reads as a hammer at
32x32", "the page shows the three panes side by side at 1280x800", "every
library compared has a licence and a last-release date"). `kalfa validate`
requires at least one.

Review is per criterion:

- The reviewer gets the product itself: the files, and for images the image
  files on a path it can open (claude `--add-dir`, codex `--image`).
- It returns one verdict per criterion (`met`, `not met`, `cannot tell`),
  each with what it saw, plus findings for anything visibly wrong that no
  criterion names.
- **Fail closed.**
  - If the task's product includes images and the reviewer lacks `see`, the
    task is blocked with `reviewer cannot see images`. Kalfa does not let a
    reviewer pass what it never looked at.
  - A verdict about a file the reviewer was not given is dropped, as
    verify_review_claims drops unverifiable claims today.
  - `cannot tell` on any criterion blocks the task.
- The reviewer comes from a different model than the producer when one is
  configured, as for code.

## B4. Deterministic checks for assets

Before review, Kalfa itself checks every file under an `asset` task's
`output`, and fails the attempt (with the reason, retried like a gate
failure) when:

- a file the task named is missing, empty, or does not decode as its
  extension says;
- an image's dimensions differ from the task's `size` (when given);
- an image is blank: a single colour, or nearly so (under 1% of pixels
  differ from the most common colour);
- the total is over `max_output_mb`.

These checks need no model and no network.

## B5. Honest reporting

The run report, `kalfa status` and the panel show a non-`build` task as
**reviewed, not tested**, list its criteria with their verdicts, and link
its products (images inline in the panel). The morning summary states it in
words: "3 tasks reviewed against criteria; taste and truth beyond the
criteria are not verified." A non-`build` task is never counted towards a
"all gates green" line.

## B6. Planning

`kalfa plan` and `kalfa spec` may emit non-`build` tasks when the goal asks
for research, images, a design or a document, and must give each `criteria`.
The planner is told which capabilities the configured agents have, and plans
no task that needs a missing one; it says in the plan summary what it left
out for that reason.

## Tests

- Validation: kinds, `output` paths, `criteria` required, a missing
  capability rejected with the capability's name.
- Capability probes against stub CLIs (with and without `--image`,
  `image_generation`, a `command` agent).
- Asset checks: a valid PNG passes; empty, undecodable, wrong-size and
  single-colour images fail with their reasons.
- Review: a stub reviewer without `see` blocks an image task; `cannot tell`
  blocks; a verdict about a file not given is dropped.
- Report: a non-`build` task reads "reviewed, not tested" in REPORT.md and
  `kalfa status --json`.

## Non-goals

- Judging taste. Criteria make a product checkable; they do not make it
  good. The report says so.
- Editing images by hand-written code (Kalfa does not become an image
  editor); a `command` agent can wrap any tool that does.
- Video and audio generation. The same kinds and checks extend to them
  later; nothing here assumes images only except B4's pixel checks.
