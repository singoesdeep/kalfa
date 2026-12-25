# 0335. A gate's empty `outputs` list marshals as absent, and its globs are checked with the cross-field checks

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
ADR 0156 tags an optional list `omitzero`, so that an absent list and an
empty one stay distinguishable in the marshalled config. The task asks for
`outputs,omitempty` on a gate, and says an empty list means no outputs. It
also left open whether the glob check lives in `gate` or in `refine`.

## Decision
- `Gate.Outputs` is tagged `omitempty`, an exception to ADR 0156 for this
  field only. Parsed, an absent list is nil and an empty one is `[]`, but
  both mean "no outputs" and both are left out of the JSON.
- The globs are checked in `refine`, beside the duplicate gate name check.
  The issue has no path; its message names the gate and the glob.

## Consequences
Code that reads `Outputs` must use `len(g.Outputs) == 0`, not a nil check.
The marshalled config cannot show that a user wrote `outputs: []`.

Like every check in `refine`, the glob check is skipped when a value
elsewhere in the config has the wrong type, so a user may see the glob issue
only after fixing that one. `ParseGate`, which runs the gate's schema alone,
does not check the globs; only `Parse` does.

## Alternatives considered
- **`omitzero`, as ADR 0156 has it.** It would keep a difference that has no
  meaning here, against the form the task specifies.
- **Checking in `gate`.** It would cover `ParseGate` and give the issue a
  path, but only tests call `ParseGate`, and the message needs the gate's
  name, which reads better beside the other check that uses it.
