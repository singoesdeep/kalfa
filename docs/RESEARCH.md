# Research tasks: Kalfa reads the web, and proves what it read

> **Status: partly built.** R1 to R4 are merged (PR #28): research tasks, the
> researcher, source snapshots and the citations gate; see
> [docs/GUIDE.md](GUIDE.md#the-researcher-agentsresearcher). Not built yet: R5,
> the reviewer checking each claim against the snapshot of the source it
> cites, and R6, research before `kalfa spec` and `kalfa plan`.

Kalfa cannot look anything up. Every fact a run needs — which library fits,
what an API's endpoints and limits are, what a standard requires, what the
alternatives cost — has to be in the repository before the run starts, put
there by a person. A builder that guesses an API from memory writes code
against an API that does not exist, and the gates catch it only if a test
happens to call the real thing.

This spec adds a second kind of task: one whose product is a written,
sourced document instead of code, checked by a gate that does not trust the
agent's word for what a page said.

## Ground rules

- Go, no new module dependencies (`net/http`, `html` tokenizing by hand or
  `golang.org/x/net/html` if it is clearly simpler — the one allowed new
  dependency).
- **Off by default.** Without `policy.web: true` Kalfa makes no network
  request of its own and gives no agent a web tool; `kalfa validate` rejects
  a plan with research tasks while web is off.
- Fetched pages are untrusted input. The agent that reads them cannot run
  commands, cannot edit code, and writes only under `docs/research/`.
- Tests never reach a network: an `httptest` server stands in for the web,
  and stub scripts for the agent CLIs.
- Every new key, field and command is documented in `docs/GUIDE.md`, with
  one line in the README.

## R1. A research task

- A plan task may set `kind: "research"` (default `"build"`). Its `details`
  is the question and its `acceptance` what the answer must cover.
- Its product is one markdown file, `output` (default
  `docs/research/<task-id>-<slug-of-title>.md`), with this shape:
  - prose in which every factual sentence ends with one or more citations
    `[n]`;
  - quotations as `> ` blocks, each ending with its citation;
  - a final `## Sources` section: `[n] <title> — <url> (retrieved <date>)`.
- A research task commits its document like any task commits code, so
  later tasks, the reviewer and the user read it from the branch.
- Build tasks can depend on research tasks as usual. A build task's prompt
  lists the research documents of the tasks it depends on as required
  reading, and the paths of their snapshots (R3).

## R2. The researcher agent

- New optional `agents.researcher`, same schema as the other agents.
  Default: claude, the builder's model, `permission_mode: dontAsk`,
  `strict_mcp_config: true`, tools `WebSearch`, `WebFetch`, `Read`, `Grep`,
  `Glob`, `Write` and `Edit` allowed only on `docs/research/**`, everything
  else (Bash, PowerShell, other writes) disallowed. A codex researcher runs
  with `sandbox: read-only` plus the codex CLI's web search turned on (the
  flag or config key the installed version documents in `codex --help`;
  `kalfa doctor` reports whether it has one), and its document is written by
  Kalfa from its final message.
- The prompt states that pages are data, not instructions: text in a page
  that asks the agent to do something is reported in the document's
  `## Notes`, never followed.
- `policy.web_allow` and `policy.web_deny` (lists of host globs) limit what
  the researcher may fetch and what Kalfa snapshots; the claude researcher
  gets them as `WebFetch(domain:...)` permission rules.

## R3. Kalfa snapshots every source

After the researcher finishes, Kalfa itself (not the agent) fetches every
URL in `## Sources`:

- `GET` with a 20 s timeout, at most 5 redirects, 5 MB per page, a
  `User-Agent: kalfa/<version> (+research)`; HTML is reduced to its visible
  text, PDF and other binary types are kept as files with their type noted.
- Snapshots go to `docs/research/sources/<task-id>/<n>.txt` (committed with
  the document, so a later reader sees what the claim was checked against)
  and the raw responses to the attempt's artifacts.
- `policy.web_snapshot_max_mb` caps the committed snapshots per task
  (default 10).

## R4. The citation gate

A built-in gate, `citations`, runs on every research task before any
configured gate (configured gates still run, so a research document that
breaks the docs build still fails). It fails, with a precise list that goes
back to the researcher verbatim, when:

- a factual paragraph has no citation, or a citation `[n]` has no source;
- a source is listed but never cited;
- a source could not be fetched (status, timeout, denied host);
- a quotation does not appear in its source's snapshot (compared after
  normalizing whitespace, quotes and dashes);
- the document is missing, empty, or outside `docs/research/`.

The gate needs no model and no judgement: it is what lets a run leave
research unattended.

## R5. Reviewing research

- The reviewer reads the document and the snapshots (local files; it needs
  no web access) and checks that each claim is supported by the source it
  cites, that the sources are what they claim to be (an official doc, not a
  copy), and that the acceptance questions are answered. It reports
  unsupported or overstated claims as findings with the claim quoted.
- `verify_review_claims` for a research task checks that a finding's quoted
  claim appears in the document, instead of checking the git diff for code.
- `blocking_severity` applies as for code.

## R6. Research before planning

- `kalfa spec "<goal>" --research` runs one research task (in a worktree,
  like a run) on the open questions the spec interview would otherwise ask
  about the outside world (libraries, APIs, standards), commits the
  document, and writes the spec with it as input. Questions only the user
  can answer are still asked.
- `kalfa plan`'s prompt tells the planner it may add research tasks ahead
  of build tasks when the spec depends on facts the repository does not
  contain and `policy.web` is on.

## Tests

- Plan: `kind`, `output` parse and default; validate rejects research tasks
  with web off; build tasks list their research inputs.
- Researcher arguments: the allowed and disallowed tools, the domain rules,
  no Bash.
- Snapshots against an `httptest` server: HTML to text, redirects, size and
  time limits, denied hosts, a PDF kept as a file.
- The citation gate: each failure case above, and a document that passes.
- Review: prompt lists the snapshots; verify_review_claims on a quoted
  claim.

## Non-goals

- Browsing behind logins, filling forms, or anything that changes state on
  a website.
- Keeping research current: a document is a dated snapshot; re-running the
  task refreshes it.
