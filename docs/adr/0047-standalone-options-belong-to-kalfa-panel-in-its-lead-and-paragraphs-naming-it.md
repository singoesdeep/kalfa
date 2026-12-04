# 0047. A standalone option in the README belongs to `kalfa panel` in the panel section's lead and in any paragraph or list item that names `kalfa panel`

- **Status:** accepted
- **Task:** F1.4
- **Reversal cost:** trivial

## Context
Finding 20261204-171053:P6:5: `tests/operator-docs.test.ts` checked only
options written after `kalfa panel` in the same span, so a standalone option
such as "suggests `--port`" in the README was never compared with the real
Commander options. The finding also asks that options of commands launched
through the panel stay outside the check. The README's panel section mixes
both kinds of standalone span: `--port` in its lead is the panel's own option,
while "anything with `--force` or `--new`" under *Why it is safe to leave
running* names options of `run`, `init` and the other commands the panel
starts. Nothing in the README marks which command a bare `` `--flag` `` belongs
to, so the test needs a rule for attribution.

## Decision
A standalone option is a backtick span that begins with `--<letter>`. It is
attributed to `kalfa panel`, and must be one of the panel command's real
Commander options, when it appears in either:

1. the lead of `## The panel` — the text before its first `###` subsection,
   whose subject is the `kalfa panel` command itself; or
2. any README paragraph, list item or table row (each list item and each
   table row is its own unit) whose text names `` `kalfa panel ``.

Standalone spans in the panel section's subsections that do not name
`kalfa panel` are taken to be about the commands the panel launches and are
not checked against the panel's options. The test is
`only attributes standalone options to kalfa panel that the real panel command has`.

## Consequences
A new panel option documented as "suggests `--host`" in the lead, or a bare
option in any sentence-group that names `kalfa panel`, fails the suite unless
the command really has it. A paragraph that names `kalfa panel` and also
discusses a launched command's option as a bare span will fail and must spell
the option with its command (`init --force`), which the README already does.
A bare panel option written in a subsection that never names `kalfa panel`
(for example in *Why it is safe*) is not checked; the rule trades that gap for
not flagging `--force` and `--new` there.

## Alternatives considered
- **Check every standalone option in the whole panel section.** Rejected:
  `--force` and `--new` there belong to launched commands, which the finding
  says to keep out.
- **Attribute by sentence.** Rejected: the busy-port sentence ("If that port
  is taken it says so, … and suggests `--port`") does not name `kalfa panel`;
  only its place in the section's lead ties it to the command.
- **Accept any option of any catalog command.** Rejected: it would let a
  made-up panel option pass whenever some other command has an option by that
  name.
