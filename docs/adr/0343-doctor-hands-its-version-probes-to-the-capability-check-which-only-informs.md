# 0343. Doctor hands its version probes to the capability check, which only informs

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context

`capability.Detect` starts with `claude --version` and `codex --version`, which
`kalfa doctor` has already run through `DoctorOptions.Probe`. That field's type
could not change, and it takes no arguments. The task asks for one line per
agent, but also for a detail that says why a capability is missing.

## Decision

- `DoctorOptions.CapabilityProbe` is a second seam, also on the panel's
  `DataDeps`. Doctor answers `--version` for `Detect` from the outcomes of
  `Probe` and sends only the other commands to `CapabilityProbe`.
- The `capabilities` check is `ok`, or `skip` without a config. Its lines are
  one per agent. A capability that `capabilities` names and the agent lacks is
  explained in the check's detail; other reasons stay in `Result.Detail`.

How each capability is detected is ADR 0344.

## Consequences

- Doctor starts at most two more processes, both codex, and none when no agent
  uses codex. The panel's Doctor view does the same.
- `kalfa doctor` and its JSON have one more check. No parity golden changed:
  those render fixed reports.
- Callers other than doctor pass a probe that also runs `--version`.

## Alternatives considered

- **Let `Detect` run `--version` again**: slower, and two answers in one report
  could disagree. Tests that stub only `Probe` would start the real CLIs.
- **Warn about a missing capability**: most agents lack one, so nearly every
  report would carry a warning about nothing wrong.
- **Print every detail under its agent**: up to three more lines per agent,
  mostly restating the obvious.
