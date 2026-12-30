# 0369. Planning itself detects whether a design can be reviewed, and says nothing about screens when the config is unusable

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context
The planning prompt has to say which gates take screenshots and whether
`kind: design` may be used. Both `kalfa plan` and the queue need that from a
config. The task left open where the shared helper lives, and
`docs/VISUAL.md` V5 speaks of a `visual` key that docs/BEYOND-TESTS.md
replaced with the `criteria` of a design task.

## Decision
- `planning.DetectScreens(ctx, cfg, probe)` builds a `planning.Screens`: the
  names of the gates that declare image outputs, and whether `capability.Pick`
  succeeds for a made-up design task. `internal/planning` therefore imports
  `internal/capability` and `internal/gates`; neither imports it.
- Without such a gate it returns the zero value and starts no process, and the
  prompt is the one from before.
- When the context ends during the detection, `Design` is false.
- `kalfa plan` detects after the interview, just before generation.
- `kalfa plan --print-prompt` treats a config that does not load as no config,
  silently. Generation still fails on it.
- The prompt says that a reviewer *that can open images* looks at the
  screenshots, since the reviewer of an ordinary task may be blind (ADR 0364).

## Consequences
- With a screenshot gate, planning and `--print-prompt` start the agents'
  CLIs for their versions and features, which can take some seconds.
- The queue detects once to plan a goal and again to check a plan with
  non-build tasks.
- A CLI that is only briefly broken makes the planner avoid `kind: design` for
  that plan, without a message.
- `--print-prompt` with a broken config prints a prompt that generation would
  never send.
- `internal/capability` and `internal/gates` can never import
  `internal/planning`.

## Alternatives considered
- **The helper in `internal/capability`.** It would have to know about gates and
  about what a prompt needs.
- **A package of its own.** One function does not need one, and there is no cycle
  to avoid.
- **Always offering `kind: design`.** ADR 0346 then refuses the plan after the
  planner has been paid for.
