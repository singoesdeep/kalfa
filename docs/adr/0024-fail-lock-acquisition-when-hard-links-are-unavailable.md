# 0024. Fail lock acquisition when the filesystem cannot hard-link, instead of falling back to a direct write

- **Status:** accepted
- **Task:** F1.8
- **Reversal cost:** moderate

## Context
ADR 0023 publishes `run.lock` by writing a temp file and `link`ing it into place, so the lock
never appears on disk empty or half-written. The first version also fell back to the old
direct `writeFileSync(path, ..., { flag: 'wx' })` when `link` failed with `EPERM`, `ENOTSUP`,
`ENOSYS` or `EXDEV`. Review showed that fallback reopens exactly the race finding
`20261203-124337:R3:1` describes: the direct `wx` write creates an empty `run.lock` first, a
rival that hits `EEXIST` reads it as unreadable, removes it as stale and takes the lock, and
both runs return from `acquireLock`. The task left open what to do when hard links are
unavailable.

## Decision
`tryCreateLock` in `src/state/lock.ts` has no fallback. When `linkSync` fails with `EPERM`,
`ENOTSUP`, `ENOSYS` or `EXDEV`, it throws a plain `Error` (with the original as `cause`) whose
message names the lock path, the error code and that hard links are required. The temp file
is still removed in `finally`, so a failed acquisition leaves nothing in the state directory.
Any other `link` error is rethrown unchanged; `EEXIST` still means "someone holds the lock".

Regression test: `tests/lock-partial-write.test.ts` > "never lets two runs both take the lock
when hard links fail with %s", which forces each of those codes from `linkSync`, pauses a
direct `wx` write of `run.lock` if one happens, races a rival in, and asserts that no two
runs acquire, that acquisition fails naming the code, and that no lock or temp file remains.

## Consequences
The lock is safe or absent, never silently unsafe: two runs can no longer both hold it
because of the filesystem they run on. The cost is that kalfa cannot run at all where the
state directory is on a filesystem without hard links (FAT32/exFAT, some network or FUSE
mounts). NTFS, ext4, APFS, btrfs and xfs all support them, so ordinary checkouts are
unaffected. `EPERM` from `link` can also mean a permissions or security-software problem on
a filesystem that does support links; that too now stops the run, with the code in the
message. A user hit by this has no in-tool override; supporting such filesystems later
needs a different atomic publication scheme (see below), not a return of the fallback.

## Alternatives considered
- **Keep the direct `wx` fallback.** Reintroduces the two-holder race; rejected by review.
- **Fallback that treats an empty/unparseable lock as held.** Closes the race but a genuinely
  corrupt lock would block every future run until deleted by hand, which `readLock`
  deliberately avoids, and it changes takeover behaviour for all filesystems' locks.
- **Lock directory via `mkdir` plus a metadata file written afterwards.** `mkdir` is atomic,
  but the metadata is again visible half-written, so the same staleness judgment problem
  returns; it is also a larger change to the lock's on-disk format than this finding needs.
- **Temp file then `rename`.** `rename` silently replaces an existing lock, losing the
  exclusive create.
