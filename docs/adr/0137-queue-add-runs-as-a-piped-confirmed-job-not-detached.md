# 0137. The panel's `queue add` is a confirmed piped job; only `auto --queue` is detached

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
docs/QUEUE.md Q2 says the command catalog gets "`queue add` and `auto
--queue` (dangerous, confirmed, detached like `run`)". The sentence can be
read as making both entries detached. The task keeps `src/panel/jobs.ts`
unchanged: it detaches only `command === 'auto'` (all of `auto`, so `auto
--queue` too) and `run` without `--dry-run` (ADR 0027).

## Decision
`queue-add` (argv `queue add [--spec <path>] -- <goal>`) is `mutating: true`
and `dangerous: true`, so the jobs API refuses it without `confirm: true`,
and refuses it with 409 `job_active` while another mutating job runs. It runs as an ordinary piped job,
like `init` or `followup`. Only `auto`, with or without `--queue`, is
detached. The other `queue` subcommands (`list`, `remove`, `skip`) stay in
`EXCLUDED`. An exclusion now names a subcommand by its words (`queue list`).
A catalog entry with a `path` names the words its argv starts with.

## Consequences
`queue add` finishes in milliseconds and prints the new goal id in its job
console. Because it is mutating, no goal can be added from the panel while an
`auto` job the panel started is running; the CLI's `kalfa queue add` still
can. If the panel stops while it runs, the job dies with the panel,
which costs nothing because the write is atomic (ADR 0125). Any later
subcommand entry has to set `path`, and the catalog test's walk descends
into command groups to check it.

## Alternatives considered
- Detaching `queue add` as well: that adds a log file, a lock-free detached
  process and polling for a command that only appends one JSON entry.
  Detaching exists so that long runs survive the panel.
- Cataloguing `queue` as a single entry with an `add` argument: commander
  sees `queue` as a command group, so argv must be `queue add`, and the
  catalog's one free-text argument is the goal.
