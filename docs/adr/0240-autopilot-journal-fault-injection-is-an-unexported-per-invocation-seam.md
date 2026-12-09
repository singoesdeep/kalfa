# 0240. Autopilot's journal writes go through an unexported per-invocation seam, `Options.journalEvent`, for fault injection in tests

- **Status:** accepted
- **Task:** T12
- **Reversal cost:** trivial

## Context
Two resume tests in `tests/auto.test.ts` run
`vi.spyOn(Journal.prototype, 'event')`:
- `saves a legacy chain's fallback plan before round zero creates run state`
- `reconciles an unjournaled running round on resume`

The spy makes the `auto_round` append throw, and passes every other event
through. The tests assert the exact error text as the chain's stop detail, and
that no `auto_round` reached the journal. Go cannot patch a method on
`*journal.Journal`. A package-level hook variable would race: the auto tests
run with `t.Parallel()`, and other chains in the same process would see the
hook.

## Decision
`auto.Options` has an unexported field `journalEvent func(typ string) error`.
Every event `autopilot.go` journals itself goes through `Options.event(j, typ, fields...)`:
`auto_start`, `config_reload_failed`, `auto_round`, `worktree_ready`, `auto_followup` and `auto_end`.
That method calls the hook first. When the hook returns an error, the method
returns it in place of the append, which is where the TypeScript spy throws.
When the hook is nil, the method is `j.Event(...)`. The runner's own journal
writes do not pass through the hook. The TypeScript spy covers them too, but
it fails only `auto_round`, which only autopilot writes.

## Consequences
- Only tests in package `auto` can set the hook. Callers outside the package
  cannot see it or use it.
- A future test that needs to fail a runner event would need its own seam in
  `internal/runner`.
- Every new autopilot journal event must use `opts.event`, not `j.Event`,
  or fault injection will not reach it.

## Alternatives considered
- A package-level `var` hook: it races with parallel tests.
- Making the journal file unwritable so the append fails: this is
  platform-specific, and it would also fail the events around `auto_round`
  that the tests expect to succeed.
- An exported `Options` field: it would widen the public API for a test-only
  need.
