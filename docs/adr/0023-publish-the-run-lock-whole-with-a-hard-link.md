# 0023. Publish the run lock whole, by writing a temp file and hard-linking it into place

- **Status:** accepted
- **Task:** F1.8
- **Reversal cost:** trivial

## Context
Review finding `20261203-124337:R3:1` holds. `acquireLock` created `run.lock` with
`writeFileSync(..., { flag: 'wx' })`, which opens (creates) the file empty and writes the
JSON afterwards. A second run that hit `EEXIST` in that window read an empty lock,
`readLock` returned `undefined`, the lock was judged stale and unlinked, and the second run
created its own. The first run then finished its write and returned too: both held the
lock. ADR 0017 named this window as a residual risk of the R3 remove-then-retry design.
Closing it needs a change to how the lock file is created, which no spec prescribes.

## Decision
`tryCreateLock` in `src/state/lock.ts` writes the full JSON to a private temp file
`run.lock.<pid>.<uuid>.tmp` (itself created with `wx`), then publishes it with
`linkSync(temp, run.lock)`. `link` fails with `EEXIST` when a lock exists, just as `wx` did,
so the exclusive-create semantics and the rest of the R3 takeover sequence are unchanged;
but the lock appears on disk already complete. The temp file is always removed afterwards
with `rmSync(temp, { force: true })`. If `link` fails because the filesystem has no hard
links, acquisition fails outright; there is no fallback to a direct `wx` write (ADR 0024).

ADR 0017 stays in force: its placeholder `LockError` is still what a lost race reports.

## Consequences
On filesystems with hard links (NTFS, ext4, APFS, ...) an unreadable `run.lock` now means a
genuinely corrupt lock, never one mid-write, so taking it over is safe. Regression test:
`tests/lock-partial-write.test.ts`.

Downsides and what remains:
- On a filesystem without hard links a run cannot start at all (ADR 0024).
- The other window 0017 names is not closed: two runs that both judge the same old lock
  stale can still race, where one removes the lock the other just created. Closing that
  needs a different takeover protocol (e.g. rename-based or lease-based), out of scope here.
- A crash between the temp write and the cleanup leaves a `run.lock.*.tmp` file in the
  state directory. It is harmless (nothing reads it) but is not swept automatically.

## Alternatives considered
- **Re-read the lock until it parses before judging it stale.** Needs a polling loop and a
  timeout, and still has to guess how long a writer may take.
- **Treat an empty/unparseable lock as held rather than stale.** A genuinely corrupt lock
  would then block every future run until a human deletes it, which `readLock` explicitly
  avoids.
- **Write temp then `rename`.** `rename` replaces an existing lock silently, losing the
  exclusive-create guarantee R3 added.
