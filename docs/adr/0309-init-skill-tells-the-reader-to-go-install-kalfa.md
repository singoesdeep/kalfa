# 0309. The skill `kalfa init` writes tells a reader to `go install` Kalfa, changing the frozen init golden

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** trivial

## Context
`kalfa init` writes `.claude/skills/kalfa/SKILL.md` and
`.agents/skills/kalfa/SKILL.md` from `AgentSkill` in
`internal/config/templates.go`. Its preconditions section told an agent that
finds `kalfa` missing from PATH to "run `npm link` once in the kalfa
checkout, or call `node <path-to-kalfa>/dist/cli/main.js` instead". After the
cutover (ADR 0307) neither works: there is no `package.json` and no `dist/`.
T4's acceptance criteria say no doc may tell a reader to `npm link` Kalfa, and
this text lands in every user project that runs `kalfa init`.

The text is pinned by the frozen parity golden `testdata/parity/init/SKILL.md`.
ADR 0307 says a golden changes only with an intended Go behaviour change and
an ADR saying why; this is that record.

## Decision
The bullet now reads: "`kalfa` not on PATH — install it with
`go install github.com/singoesdeep/kalfa/cmd/kalfa@latest` (or a binary from
the GitHub releases page) and put its directory on PATH." The template and
the golden are changed together, byte for byte; nothing else in the skill
changes.

## Consequences
- `kalfa init` output now differs from what the TypeScript wrote for this one
  bullet. Skills already written into user projects keep the old text until
  `kalfa init --force` rewrites them.
- The skill names the module path; if the module moves, this text, the README
  and the release workflow all change together.

## Alternatives considered
- **Leave the template alone.** It would keep telling agents to run a
  command that fails, and it violates the task's "no doc tells a reader to
  npm link Kalfa".
- **Point at the README instead of naming a command.** An agent reading the
  skill in a user project has no Kalfa README at hand; one concrete command
  is what lets it fix the precondition.
