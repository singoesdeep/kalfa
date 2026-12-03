# 0016. A timed-out or aborted gate has its whole tree SIGKILLed at once, through a shared `killTree` with an opt-in descendant sweep

- **Status:** accepted
- **Task:** R1
- **Reversal cost:** trivial

## Context
SPEC R1 asks for one tree-kill helper shared by `provider.ts` and `gates.ts`,
reusing the `ps`-based descendant listing in `src/runner/stop.ts`, while
leaving the agents' POSIX kill (a plain `SIGKILL` of the child) unchanged. It
does not say whether a gate's descendants get a SIGTERM grace period, as
`kalfa stop` gives the runner (ADR 0006), or where the shared helper lives.

## Decision
`src/process/kill-tree.ts` exports `killTree(child, { descendants? })` and
`STDIO_DRAIN_MS` (moved unchanged from `provider.ts`). On Windows it runs
`taskkill /PID <pid> /T /F`, fire and forget, as before. On POSIX it sends
`SIGKILL` to the child; with `descendants: true` it first lists the child's
descendants with `listProcesses` + `parseProcessTable` + `descendantsOf` from
`stop.ts` (`listProcesses` is now exported) and SIGKILLs each, deepest first,
ignoring individual signal failures and a failing `ps`. `provider.ts` calls it
without the option (behaviour unchanged); `runShell` in `gates.ts` passes
`descendants: true` on timeout and abort, and settles on `exit` plus a
`STDIO_DRAIN_MS` drain as well as on `close`.

## Consequences
A gate that outlives its timeout, or a Ctrl-C, ends within about the drain
window. Gate processes get no chance to clean up (no SIGTERM first) — the same
as the existing `child.kill('SIGKILL')` did for the shell. A descendant spawned
after the `ps` snapshot escapes, as in ADR 0006; the drain still lets the gate
return. Kill failures are not reported: the gate's outcome is already "timed
out" or "aborted". `kill-tree.ts` depends on `runner/stop.ts`.
Without `ps` (for example a slim container image), only the shell is killed:
the gate still returns after the drain, but the grandchild keeps running.
Output a survivor writes after the gate has settled is dropped, because the
caller has already closed its sinks.

## Alternatives considered
- Reuse `systemTreeKill` (SIGTERM, 5 s grace, SIGKILL): adds 5 s to every
  timeout and is async with error reporting the timer path has no use for.
- Process groups (`detached: true` + `kill(-pid)`): changes how Ctrl-C reaches
  gates, and the spec asks to reuse the `ps` listing.
- Moving the `ps` helpers out of `stop.ts` into the new module: a larger diff
  touching `kalfa stop` for no behavioural gain.
