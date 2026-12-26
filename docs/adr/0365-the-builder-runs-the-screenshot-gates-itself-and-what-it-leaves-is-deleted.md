# 0365. The builder runs the screenshot gates itself on a port of its own, and what it leaves is deleted before its work is checked

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
docs/VISUAL.md V3 has the builder take and open its own screenshots. Doing so
leaves images in the worktree. ADR 0349 fails a product attempt on any path
outside its output, so a design builder would fail for following its prompt.
The gate's command can hold `{port}`, which has no value until a gate runs,
and the prompt already lists that command, as written, among the verification
commands.

## Decision
- The section is added for the task's own gates with an output glob that ends
  in an image extension, on every attempt and for every kind of task. A maker
  with provider `command` does not get it.
- Each such gate with `serve` gets a port from the pool serve gates use, held
  from before the prompt is built until the builder has ended. If one cannot be
  had, the ports taken so far are let go and the prompt is the one without the
  section.
- For these gates the port is filled in among the verification commands too, so
  that the prompt never shows the same command in two forms, one of which
  cannot be run. The section says that Kalfa's own run uses another port.
- After a builder that succeeded, `gates.RemoveLeftOutputs` deletes what matches
  any glob of these gates, whether or not the prompt had the section. It runs
  after commits of the builder's are undone, since until then its images would
  be in HEAD, and before the product check, the tree hash and the diff. Files in
  HEAD and files under a product task's output stay. Nothing is reported.

This refines ADR 0349: a path outside the output that matches a declared output
of an image gate no longer fails the attempt. ADR 0336 still decides what
matches and what HEAD protects.

## Consequences
- A new image that a builder means to add, but that matches such a glob, is
  deleted. The gate's own cleanup did that already, only later, so a glob still
  has to name a directory of its own. The same goes for uncommitted work of
  earlier tasks when `commit_per_task` is off.
- All globs of an image gate are cleaned, so a `dist/**` beside the images is too.
- An image in HEAD that the builder's run rewrites stays changed. For a product
  task that is still a stray change, as it is when the gate rewrites it.
- A builder's server is outside Kalfa's control: one it does not stop can keep
  running and hold files, and the check that follows then reports them.
- The builder's own run takes no gate slot, so parallel lanes can load the
  machine more than `policy.gate_slots` suggests.
- The port is held against Kalfa's gates in the same process only. Another
  program can still take it.

## Alternatives considered
- **Leaving matching files out of the stray check** instead of deleting them.
  They would still be in the diff, the tree hash and the commit.
- **Deleting only images.** The command leaves its other declared outputs too.
- **Leaving `{port}` in the prompt** for the builder to choose a port. Two lanes
  could choose the same one.
- **Failing the attempt without a port.** The section helps the builder; the
  gate still decides.
