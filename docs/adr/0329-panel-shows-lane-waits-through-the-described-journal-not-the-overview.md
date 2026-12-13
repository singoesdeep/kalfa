# 0329. The panel shows lane waits through its described journal, not as a new field of `/api/overview`

- **Status:** accepted
- **Task:** L3
- **Reversal cost:** trivial

## Context
L3 asks that `kalfa status` "and the panel's status data" show the lanes of
a parallel run the way the TypeScript did, including lanes waiting for a
gate slot (ADR 0312) or for the machine (ADR 0314).

`kalfa status` already does: the plain board lists every running lane with
its worktree ("running now: N"), and for a live run it lists the open
`gate_slot_wait` and `load_wait` entries read with `journal.SlotWaits` and
`journal.LoadWaits`. ADRs 0312 and 0314 name `kalfa status`,
`kalfa status --watch` and the journal as where waits are shown. They say
nothing about the panel.

The panel's `/api/overview` serves the run record, `live`, the per-task
records (with each lane's `worktree`) and the task counts. It does not serve
the waits. `/api/journal` serves every journal event with the
one-line description `journal.Describe` gives it, and that describer already
words both waits ("waiting for a gate slot for test — 1 of 1 in use",
"lane waits for the machine: …"). The TypeScript panel had no gate slots
or machine admission, so it gives no precedent. The open question was
whether the panel's status data needed a `waits` field in the overview.

## Decision
Add no field. The panel's status data for a parallel run is what it already
serves:

- `/api/overview`: `live`, `run.parallel`, `counts.running`, and each
  running task's record with its lane `worktree`;
- `/api/journal`: the `gate_slot_wait`, `gate_slot_acquired`, `load_wait`
  and `load_admitted` events, each described as `kalfa status --watch`
  prints it.

`TestPanelDataShowsTheLanesOfARunningParallelRun` (internal/panel) pins
both halves with the parallel-2 state fixture, a live lock and a journal
holding both kinds of wait. `TestStatusShowsTheLanesOfARunningParallelRun`
(internal/cli) pins the same run in `kalfa status`. The panel UI's
JavaScript is unchanged.

## Consequences
- No change to the overview's JSON shape, so no panel golden, UI code or
  exact-JSON test moves.
- A panel client that wants the list of open waits has to fold the journal
  itself (a wait is open until its `gate_slot_acquired` or `load_admitted`).
  `kalfa status` does that fold in Go and the panel does not. The two
  surfaces agree on the events but not on a ready-made list.
- The panel's task board still derives a lane's phase only from `phase`
  and start events. A waiting lane may therefore show the phase it was last
  in, such as a gate or prompt preparation, rather than "waiting", until a
  later change teaches `board.js` the wait events. That is UI work with no tests in this
  repository, so it was left out of this task.

## Alternatives considered
- **Add `waits: {slot: [...], load: [...]}` to `/api/overview`, live-only,
  from `journal.SlotWaits` and `journal.LoadWaits`.** This mirrors
  `kalfa status` exactly. But it changes a served shape that nothing in the
  UI reads yet, and no ADR asks for it. It is cheap to add later, behind the
  same two readers. Rejected for now.
- **Teach the UI's `phasesFromEvents` the wait events.** This is the visible
  fix for the board's wording. It is untestable here (no JavaScript test
  harness) and it is UI behaviour, not status data. Noted for later instead.
