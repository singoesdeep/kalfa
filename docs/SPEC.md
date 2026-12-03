# Kalfa: fixes from the December 2026 code review

A read-through of Kalfa's own source found two reproduced bugs and a handful of smaller
defects. This document specifies the fix for each. Every task in `kalfa.plan.json` points
back to a section here. (The previous contents of this file, the W1–W7 spec for the tohum
weaknesses, are in git history; comments in the code that say "SPEC W4" refer to that.)

## Ground rules for every task

- **Compatibility.** Run state, plans and configs from before this change must still load
  and resume, including the fixture `tests/fixtures/state/interrupted-run.state.json`.
  Do not bump `schemaVersion`. No new config keys.
- **No real side effects in tests.** Tests use temp directories. A test may spawn, signal
  and kill only processes it started itself. No test may read or write a real `.kalfa/`
  outside a temp dir.
- **Regression tests are real.** Every fix comes with a test that fails before the fix and
  passes after it, and that exercises the real code path (the exported function the runner
  calls), not a copy of the logic.
- **Both platforms.** CI runs on Ubuntu and Windows. Every test added here must pass on
  both; guard with `process.platform` only where behaviour truly differs.
- **Paths.** Relative imports in `src/` end in `.js`. No new runtime dependencies.
- **Existing tests.** Never weaken or delete an existing assertion. When a behaviour
  change makes an existing test wrong, update its expectation in the same task and say
  why in the task report.
- **Scope.** Do exactly what the section says. If you see a risk outside it, note it in
  your report instead of building for it.

## R1. A gate's `timeout_ms` is not enforced

`runShell` in `src/gates/gates.ts` spawns the gate with `shell: true`, and on timeout (or
abort) calls `child.kill('SIGKILL')` and then waits for `close`. That kills only the shell.
The real command is a grandchild that keeps the inherited stdout/stderr pipes open, so
`close` does not fire until the grandchild exits by itself. Reproduced on Windows: the gate
`node -e "setTimeout(()=>{},15000)"` with `timeout_ms: 1000` returned after 15 seconds. A
gate that never exits (a test runner in watch mode) hangs the run for good. Ctrl-C has the
same problem. `isolation.setup` commands and the gates re-run at landing go through the
same `runGate`, so they are affected too.

`src/agents/provider.ts` already solved this for agents: `killTree` (`taskkill /T /F` on
Windows) and a bounded drain started on `exit` (`STDIO_DRAIN_MS`), so the promise settles
even when `close` never comes.

**Fix.**

1. On timeout and on abort, kill the gate's whole process tree, not just the shell. On
   Windows use `taskkill /PID <pid> /T /F` as `provider.ts` does. Elsewhere kill the
   shell's descendants as well as the shell; `src/runner/stop.ts` already has the
   `ps`-based descendant listing — reuse it rather than writing a second one. Share one
   tree-kill helper between `provider.ts` and `gates.ts` (move it to a small module both
   import); do not change what `provider.ts` does on POSIX today beyond that move.
2. Settle on `exit` plus a bounded drain as well as on `close`, exactly as `runProcess`
   does, so a surviving descendant that holds a pipe cannot keep the gate from returning.
3. A timed-out gate still reports `ok: false`, the `Gate "<name>" timed out after <n>ms.`
   line, and whatever output arrived.

**Tests.** A gate running `node -e "setTimeout(()=>{},30000)"` with `timeout_ms` of about
500 returns `ok: false` within a few seconds, on both platforms. The same for an abort
signal fired shortly after start. Clean up any process the test leaves behind.

## R2. The first line of `git status` is mis-parsed

`git()` in `src/git/git.ts` trims the whole output. `git status --porcelain` lines are
`XY <path>` with a significant leading space when X is blank, so when the first line is
` M src.txt` the trim turns it into `M src.txt`, and every caller that does
`line.slice(3)` reads `rc.txt`. Reproduced:

- `pendingFiles()` returns `["rc.txt"]` for an unstaged change to `src.txt`.
- `restoreTree()` in `src/runner/lanes.ts` then fails to restore that file after landing
  gates modified it, so the change rides into the next `kalfa: landed <task>` commit.
- `uncommittedWarning(uncommittedChanges(repo))` in `src/runner/workspace.ts` omits the
  "The agents will not see docs/SPEC.md" lines when `docs/SPEC.md` is modified but not
  staged and sorts first; staged, it prints them.
- `src/doctor/doctor.ts` (the `clean tree` check) parses the same lines the same way.

Separately, git quotes a path that contains spaces or non-ASCII bytes as a C string with
octal escapes (`"t\303\274rk\303\247e.txt"`). The callers strip the quotes and never undo
the escapes, so such a path does not match the file on disk.

**Fix.** Parse status once, correctly, in `src/git/git.ts`: read
`git status --porcelain -z --untracked-files=all` (NUL-separated, paths never quoted,
a rename's original path as the following field) without trimming away the leading
status column, and expose entries of the form `{ code: string; path: string; origPath?: string }`.
Rebuild `statusLines`, `pendingFiles`, `isClean` and every caller listed above on top of
it, so no caller slices a raw line any more. `statusLines` may keep returning strings for
the callers that only compare before/after or print them, but those strings must keep the
two-character status column intact. Do not change what any other `git()` call returns.

**Tests.** In a temp repository: an unstaged modification to a tracked file that sorts
first is reported with its full path by `pendingFiles`; `restoreTree` restores it;
`uncommittedWarning(uncommittedChanges(repo))` names `docs/SPEC.md` when that file is
modified and unstaged; a file whose name contains a space and a non-ASCII character
round-trips through `pendingFiles` and is restored by `restoreTree`; a rename reports the
new path.

## R3. The run lock is not taken atomically

`acquireLock` in `src/state/lock.ts` reads the lock, then writes it with a plain
`writeFileSync`. Two `kalfa run` processes started together can both see no lock and both
write one; the second silently replaces the first and both run.

**Fix.** Create the lock with an exclusive create (`flag: 'wx'`). On `EEXIST`: if the
existing lock's pid is alive and `force` is not set, throw the same `LockError` as today;
if it is stale, unreadable, or `force` is set, remove it and retry the exclusive create
once — and if that second create also hits `EEXIST`, another process won the race, so
throw `LockError` naming the lock now on disk. Release behaviour, the lock's JSON shape
and every message stay as they are.

**Tests.** A second `acquireLock` while the first holder is "alive" (injected `isAlive`)
still throws `LockError`; a stale lock is still taken over; a corrupt lock file is still
taken over; `force` still takes a live lock; the lock file is created with exclusive
semantics (a lock that appears between the stale check and the create is not overwritten —
inject or simulate that window rather than racing real processes).

## R4. Multi-byte characters are corrupted at chunk boundaries

`runProcess` in `src/agents/provider.ts`, `runShell` in `src/gates/gates.ts` and the
stderr reader in `src/cli/notify.ts` decode each `data` chunk with
`chunk.toString('utf8')`. A UTF-8 character split across two chunks becomes two U+FFFD
replacement characters, in the artifacts, in gate feedback, and inside the JSON lines the
claude and codex parsers read.

**Fix.** Decode each stream with one `StringDecoder('utf8')` per stream (or
`stream.setEncoding('utf8')`), and flush the decoder when the stream ends so trailing
bytes are not lost. Nothing else about chunking, `onOutput`, `onLine` or the sinks changes.

**Tests.** A child process the test spawns writes the bytes of a multi-byte character
(for example `ş` or `€`) in two separate writes with a delay between them; `runProcess`
and `runGate` both return the character intact, with no U+FFFD.

## R5. A claude run with no result object is scored as a success that cost $0

`parseClaudeResult` in `src/agents/provider.ts` falls back, when stdout holds no parseable
result object, to `{ text: stdout.trim(), costUsd: 0, subtype: 'unparseable', aborted: false }`.
`invokeClaude` then reports `ok: true` (if the exit code was 0), `costQuality: 'reported'`
and `costKnown: true`. Kalfa always runs claude with `--output-format stream-json`, whose
last line is the result object; a transcript without one did not finish normally, and its
cost is not zero, it is unknown.

**Fix.** Keep the raw text (the worker's output must not be lost), but a result with
subtype `unparseable` is `aborted: true`, `describeAbort('unparseable')` says plainly that
the CLI ended without a result object so the work cannot be taken as complete, and
`invokeClaude` reports that run's cost as unknown (`costQuality: 'unknown'`,
`costKnown: false`) so totals show as a floor (`$x+`). A normal result line is handled
exactly as before.

**Tests.** `parseClaudeStream` on a transcript with no `result` line yields
`aborted: true` and keeps the text; on a normal transcript nothing changes. A test at the
`AgentInvoker` level if the existing tests have a seam for it; otherwise say in the report
that the invoker mapping is covered by the pure-function tests only.

## R6. Documentation and packaging

- **Safety wording.** `README.md` (*Safety*) says Kalfa never deletes a branch and never
  force-removes a worktree, and the header comment of `src/git/git.ts` says nothing there
  rewrites history. Parallel lanes do all three — `git branch -D`, `git worktree remove
  --force --force`, `git rebase`, `git branch -f` — but only on Kalfa's own scratch lane
  branches and lane worktrees (`<run-branch>--<task>`), after the work is committed
  elsewhere. Say that precisely in both places: the run branch, the user's branches and
  the run's worktree are never deleted, forced or rewritten; lane scratch branches and
  lane worktrees are Kalfa's own and are. Do not change any code behaviour.
- **Typos.** `README.md` has `'''` where `'` is meant (three places), and the
  *Development* section refers to *No quality measurement* as "below" when it is above.
- **Package contents.** `package.json` has no `files` field, so `npm pack` ships `src/`,
  `tests/`, `bench/`, `.github/`, `kalfa.plan.json` and the rest. Add
  `"files": ["dist", "README.md", "LICENSE"]`. Remove `"main": "dist/index.js"`: there is
  no such file and Kalfa is a CLI, not a library. `bin` stays.
- **README additions.** Where the README describes gates, say that a gate that times out
  has its whole process tree killed. Remove nothing from *Known limitations* unless this
  spec fixed it.

**Tests.** A test that reads `package.json` and asserts `files` is exactly the list above,
`main` is absent and `bin.kalfa` is `dist/cli/main.js`. If `tests/operator-docs.test.ts`
already asserts README wording, extend it for the corrected safety sentence.

## Non-goals

- No change to how agents are invoked, to prompts, the autonomy contract, pricing, plans,
  replanning, followup, the board, or the journal format.
- No change to POSIX kill semantics for agents (`provider.ts`) beyond sharing the helper.
- No process-identity or pid-reuse detection for the lock (ADR 0005 stands).
- No retention, pruning or cleanup features for worktrees or artifacts.
- No new config keys, no new runtime dependencies, no `schemaVersion` bump.
- Do not touch `bench/` or `scripts/`.
