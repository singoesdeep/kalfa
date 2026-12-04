# Kalfa panel: the design world

This document records the visual world of the panel (`src/panel/ui/`). It stands in for
the Impeccable skill's PRODUCT.md and DESIGN.md. Every view the panel gains later is built
inside this world: same tokens, same components, same signature move. A new token goes in
`css/tokens.css` **and** here.

The surface's mode is **Operate**: the operator came to get a job done. The world lends
type, palette, density and one signature move; the layout, navigation and controls are the
standard ones of a build console.

## How the direction was chosen

The skill's question, concept-roll and decision-page steps need a person; this build ran
unattended, so the thinking was done here instead.

**Mechanism.** One agent writes, another reviews, machines approve; the panel shows a
plan's tasks being worked through in order, overnight, with no one watching.

**Category default (the rut).** A dark CI console: near-black ground, one neon green or
purple accent, monospace everywhere, big rounded number tiles across the top. Its
predictable opposite is a cream, serif, "calm" editorial dashboard. Both are out.

**Candidates from the operator's world** (not from the tools they operate), by resonance:

1. *A railway or ferry timetable and its route strip* — stations in a fixed order, the
   train's position on the line, times in tabular columns. Carries the mechanism exactly:
   tasks are stops in execution order, the run is the vehicle moving down the line.
2. *A workshop job ticket / work order* — numbered ticket, sign-off boxes, carbon colours.
3. *A night-shift handover note* — what happened, what needs the day shift.
4. *Swiss/DIN wayfinding signage* — strong blue fields, one sans, pictograms.
5. *İznik tile colour* (cobalt, turquoise, coral on white) — the Turkish workshop's palette.
6. *A laboratory notebook* — ruled ledger, signed entries (banned as costume).
7. *Braun/Ulm product design* — warm grey bodies, one indicator colour.

**Directions weighed.**

- *Handover note* (3): honest to the morning moment but has no structure of its own for a
  running task; it reads as a document, not a console. Rejected on product clarity.
- *Signage blue* (4) + *Braun* (7): clean but category-guessable — "a blue SaaS
  dashboard". Rejected as the default wearing a coat.
- *Timetable* (1), fused with the *wayfinding* blue field (4) for the shell and the
  *İznik* turquoise (5) for the live state: chosen. It gives the board a real structure
  (the route line) that no other build console has, keeps every control standard, and its
  colour does jobs: a committed cobalt shell, turquoise only where something is live.

## Use scene and the default theme

The operator reads this at a desk in the morning, in daylight, coffee next to the
keyboard, deciding what needs them before the day starts; the late-night check before
bed is the second, shorter visit. **Light is the primary composition** and was designed
first. Dark is composed separately for the night check, not inverted. The page follows
`prefers-color-scheme`; the theme switch in the shell overrides it for the session
(`sessionStorage`, never `localStorage`).

## Colour strategy

**Restrained with a committed shell.** Neutrals are tinted toward the cobalt hue (250–260),
never pure grey, black or white. Colour owns one region outright — the navigation rail,
a cobalt field — and otherwise appears only where it carries meaning: state, selection,
the live indicator and the primary action. All values are OKLCH and live only in
`css/tokens.css`.

| Token | Job |
|---|---|
| `--color-ground` | The page ground: a cool, faintly blue stone. |
| `--color-surface` | Raised working areas: tables, panels, the console. |
| `--color-surface-sunken` | Inset areas: the console body, code, inputs. |
| `--color-line` | Hairline borders and row separators. |
| `--color-line-strong` | Control borders, table header rule. |
| `--color-text` | Body text (blue-black, never pure black). |
| `--color-text-muted` | Secondary text, labels, timestamps. |
| `--color-text-faint` | Placeholders and disabled text (still AA on its ground for placeholders). |
| `--color-shell` | The navigation rail: the committed cobalt field. |
| `--color-shell-text` | Text on the rail. |
| `--color-shell-muted` | Secondary text on the rail (repo, branch). |
| `--color-shell-active` | The current view's tab on the rail. |
| `--color-accent` | The primary action and links; the route line's travelled segment. |
| `--color-accent-text` | Text on an accent fill. |
| `--color-accent-soft` | Selection tint: the selected row, the selected job. |
| `--color-live` | Turquoise: something is happening now (running task, live run). |
| `--color-live-soft` | Background tint behind a live state. |
| `--color-done` | Green: done, passed, finished cleanly. |
| `--color-done-soft` | Background tint behind done. |
| `--color-blocked` | Vermilion: blocked, failed, died — needs the operator. |
| `--color-blocked-soft` | Background tint behind blocked. |
| `--color-warn` | Amber: needs you without having failed (protected paths, stale). |
| `--color-warn-soft` | Background tint behind a warning. |
| `--color-skipped` | Neutral slate: skipped, cancelled — not a failure, not progress. |
| `--color-focus` | The focus ring. |
| `--color-selection` | Text selection background. |
| `--color-ansi-red` … `--color-ansi-white` | ANSI output colours in the console, mapped to the palette (`red`, `green`, `yellow`, `blue`, `magenta`, `cyan`, `white`, `black`, and `--color-ansi-bright` for bold-bright). |

State is never carried by colour alone: every status has a label and an icon from one
authored SVG sprite (`src/panel/ui/icons.svg`, 1.5 stroke on a 16 grid).

## Type

Two families, both system stacks (no web fonts — nothing leaves the machine):

- `--font-sans`: `system-ui, "Segoe UI", -apple-system, "Helvetica Neue", Roboto, sans-serif`
  for everything a person reads: labels, headings, prose, buttons.
- `--font-mono`: `ui-monospace, "Cascadia Mono", "SF Mono", Menlo, Consolas, monospace`
  only for output, code, ids, hashes, paths and numbers in tables, always with
  `font-variant-numeric: tabular-nums`.

Five sizes on a tight scale (~1.15), fixed rem: `--text-xs` 0.75rem (meta, badges),
`--text-sm` 0.8125rem (tables, console), `--text-md` 0.875rem (body, controls),
`--text-lg` 1.0625rem (section headings), `--text-xl` 1.375rem (the view title, the goal).
Hierarchy comes from weight (400 / 600) and space before size. Prose is capped at
`--measure` (68ch). Headings are sentence case; no eyebrow labels.

## Density

Compact, for a screen read at a glance: base text 14px, table rows `--row` (2rem), a 4px
spacing scale (`--space-1` 0.25rem … `--space-8` 3rem). Tight inside groups, generous
between them; more space above a heading than below. Radii are small and few:
`--radius-sm` 3px controls/badges, `--radius-md` 6px panels. One shadow token,
`--shadow-pop`, used only by the confirmation dialog.

## The signature move: the route line

The task board on the Run view is set as a timetable: tasks are **stops** in execution
order, and a vertical **route line** runs through the status column connecting each stop's
status icon to the next. The segment behind the vehicle (tasks done, blocked or skipped)
is drawn solid in `--color-accent`; the segment ahead is a dashed `--color-line-strong`;
the stop where the run is now carries the turquoise live state, its phase (builder,
gates, review, landing) printed beside it like a platform number. A blocked stop breaks
the line's colour to vermilion at that stop.

It lives in the status column of `.board` (`.route`, `.route-stop`, drawn with CSS on the
cell, no images), and nowhere else on the Run view. Later views reuse it exactly where
an ordered sequence is the content: History (a run's tasks and an attempt's sequence) and
Plan (execution order and waves). It is never decoration on a list that has no order.

## Layout

- **Shell:** a cobalt rail on the left (15rem) with the product name, the repository name
  and branch, the run indicator, the eight views and the theme switch. Under `48em` it
  collapses to a top bar with a `details` menu holding the views. The page never scrolls
  sideways; tables scroll inside `.table-wrap`.
- **Run view:** the run header (goal as the page title; run id, branch, worktree,
  started, elapsed, cost as a key-value strip) and the actions; then "What needs you"
  when anything does; then a two-column work area — the board (wide) and the selected
  task's detail — with the live feed below the board.
- **Commands view:** the command list (left), the selected command's form with the
  command line built live (centre), and the console with the job list (right, or below
  on narrow screens).
- **History:** three depths on one route. The run list is one table (state, goal, run id,
  started, task counts, cost, branch, the run it follows). A run is its header strip, the
  tasks as a `.board` with the route line (the order the run recorded), and the run-level
  files (setup logs, plan revisions) as disclosures. An attempt is a breadcrumb, a header
  strip (outcome badge, costs, time, findings), tabs for sibling attempts, then two
  columns: the artifact table (left, sticky) and the open artifact's viewer (right).
- **Plan:** the goal as the title with a key-value strip, dependency warnings as notices,
  the parallel waves as a table, then the tasks in execution order as numbered stops
  separated by hairlines (`.plan-task`), each with After, Wave, Blast radius, Files,
  details and acceptance. Numbers are used because the order is the content.
- **Findings:** status counts beside the title, a filter bar (status, severity, search),
  the ledger table, the round trend table, and the review documents as links.
- **Documents:** a sticky list grouped as current run, specification, review documents and
  decision records (left), and the selected document rendered as prose (right).
- **Doctor:** the verdict badge and counts first with a "Run again" button, then the
  failing checks as "what needs you" items, then every check in one table.
- **Config:** one section per group — agents side by side, gates as a table, policy with
  cost ceilings first and denied commands collapsed, observability, notify, isolation,
  pricing — then the raw `kalfa.yaml` and the autonomy contract under disclosures.

## Component vocabulary

All in `css/components.css`; views compose them and add only layout in `css/views.css`.

- `.nav` / `.nav-link` (`aria-current="page"`) — the rail's view list.
- `.run-indicator` — the global run state: no run / live + elapsed / finished / needs you / died.
- `.badge` + `.badge--<status>` — status badge: icon + label, tinted soft background.
- `.icon` — an SVG `<use>` of the sprite, `currentColor` stroke, 1em.
- `.btn`, `.btn--primary`, `.btn--danger`, `.btn--quiet`, `.btn--small` — buttons.
- `.field`, `.field-label`, `.field-help`, `.input`, `.select`, `.check` — form controls.
- `.kv` — key-value list (`dl`), as a strip (`.kv--strip`) or a column.
- `.table`, `.table-wrap` — data tables, sticky header, tabular numerals.
- `.tabs` / `.tab` (`aria-selected`) — tab strip.
- `.disclosure` — `details`/`summary` with a chevron icon.
- `.dialog` — the native `<dialog>` confirmation for dangerous actions; the only modal.
- `.console` — output pane: toolbar (status, exit, duration, copy, wrap, cancel), body
  (stdout plain, stderr marked by a gutter glyph and the blocked hue, stdin echoed muted),
  input line; ANSI colours mapped to `--color-ansi-*`.
- `.feed` — the live journal feed, one line per event, sticks to the bottom; a
  "Jump to latest" button when the operator has scrolled up.
- `.state` with `.state--empty`, `.state--loading`, `.state--error` — designed states:
  an icon, one sentence of what is true, one of what to do next, and the action.
- `.skeleton` — loading placeholder rows.
- `.prose` — rendered markdown (from `js/lib/markdown.js` via `js/viewers.js`), capped at
  `--measure`; markdown headings start at `h2` so the view title stays the only `h1`.
  Quotes are a tinted, fully bordered box, never a bar down one side. A relative link
  with no in-panel target is `.prose-dead-link` text (ADR 0036).
- `.diff` — the unified diff: old and new line numbers, a gutter sign (`+`, `−`) that
  carries the change without colour, and `--color-done-soft` / `--color-blocked-soft`
  row tints; hunk headers on `--color-accent-soft`. One file per disclosure, built when
  first opened; `.diff-add` / `.diff-del` for the +/− counts.
- `.artifact-text` — plain text, logs and JSON: sunken, scrolls inside itself.
- `.tool-list` / `.tool-row` — one tool call per row (time, tool, summary), its JSON
  under a disclosure.
- `.finding-list` / `.finding` and `.gate-list` / `.gate-item` — one item per row,
  hairline-separated, a `.finding-head` line of badge + location/metrics, then the text.
- Status model additions (labels and icons, no new colours): gate `passed`; doctor
  `ok`, `warn`, `fail`, `skip`; ledger `open`, `fixed`, `rejected`; severities
  `blocker`, `major`, `minor`.

## Motion

Only to explain a change of state, 150–200ms ease-out: the live stop's pulse, the
dialog's entrance, a row selection tint. None under `prefers-reduced-motion: reduce`.

## Browser surfaces

Text selection (`--color-selection`), caret (`--color-accent`), scrollbars
(`scrollbar-color`), focus rings (`:focus-visible` with `--color-focus`, 2px offset) and
link underline offset are all themed from the palette.
