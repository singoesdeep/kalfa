# 0338. A gate's `command_started` vouches for its server's log in History

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
ADR 0144 hides a `landing-gates/` file in History when the attempt has no
landing results and no `command_started` of the latest execution cites it. A
gate with `serve` now also leaves `landing-gates/<gate>/serve.log`. The task
puts `serveLogPath` on the command's end event and in the gate results, not on
`command_started`, so the log would be hidden while a landing check runs and
after a runner was killed during one.

## Decision
`command_started` keeps its fields. `walkAttempt` in
`internal/panelui/ui/js/lib/artifacts.js` adds `<folder>/<gate>/serve.log` to
the cited set whenever the event cites a stream log of that gate under `gates/`
or `landing-gates/`. ADR 0144 is otherwise unchanged.

## Consequences
- The server's log is listed whenever the gate's stdout and stderr are.
- The path is derived from the store's layout and not read from the event. A
  change of where `serve.log` is written has to be made here too.
- If `serve` was removed from the gate between two executions of the same
  attempt number, the earlier execution's `serve.log` is listed as the later
  one's when the later one was killed in its landing check.

## Alternatives considered
- **`serveLogPath` on `command_started`.** Exact, but it adds a field to an
  event the task leaves alone.
- **Cite it from `command_finished`.** That event is missing in just the case
  ADR 0144 is about, a runner killed during the gate.
