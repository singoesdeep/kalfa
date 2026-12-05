import { randomUUID } from 'node:crypto';
import { existsSync, linkSync, readFileSync, renameSync, rmSync, unlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { ensureStateDir } from './dir.js';

/**
 * One run at a time, per repository.
 *
 * Two concurrent runs in one working tree is not a race to lose gracefully —
 * it is data loss. They interleave commits, each `git add --all` sweeps up the
 * other's half-finished work, one's `git stash` swallows the other's edits,
 * and both write `.kalfa/state.json` with a last-writer-wins clobber. There is
 * no partial-credit outcome; the whole night is ruined.
 *
 * It is an easy mistake to make: kick off a run, forget it is going, open a
 * second terminal in the morning and start another.
 *
 * The lock records the pid so a crashed run does not block the next one
 * forever — a lock whose process is gone is stale and gets taken over.
 */

export interface LockInfo {
  pid: number;
  runId: string;
  startedAt: string;
  /** Free-text so a human reading the file knows what holds it. */
  command: string;
}

export class LockError extends Error {
  constructor(
    message: string,
    readonly held: LockInfo,
  ) {
    super(message);
    this.name = 'LockError';
  }
}

function lockPath(cwd: string, stateDir = '.kalfa'): string {
  return join(cwd, stateDir, 'run.lock');
}

export function readLock(cwd: string, stateDir = '.kalfa'): LockInfo | undefined {
  const path = lockPath(cwd, stateDir);
  if (!existsSync(path)) return undefined;
  try {
    return JSON.parse(readFileSync(path, 'utf8')) as LockInfo;
  } catch {
    // A corrupt lock is treated as no lock: refusing to run because we cannot
    // parse our own bookkeeping would be worse than the race it guards.
    return undefined;
  }
}

/** Thrown by `readLockStrict` for a lock file that exists but is not a lock. */
export class MalformedLockError extends Error {
  constructor() {
    // Fixed text on purpose: a parser message would quote the file, and the
    // lock's contents beyond pid and start time are not for display.
    super('the run lock exists but is not a valid lock');
    this.name = 'MalformedLockError';
  }
}

/**
 * The lock, told apart three ways: `undefined` when there is none, the lock
 * when it is one, and `MalformedLockError` when the file exists but is not
 * a JSON object with a positive integer pid and string runId, startedAt, and command.
 *
 * For reporting only. Liveness and acquisition keep using `readLock`, which
 * treats a corrupt lock as no lock.
 */
export function readLockStrict(cwd: string, stateDir = '.kalfa'): LockInfo | undefined {
  let text: string;
  try {
    text = readFileSync(lockPath(cwd, stateDir), 'utf8');
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return undefined;
    throw err;
  }
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    throw new MalformedLockError();
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) throw new MalformedLockError();
  const lock = value as Record<string, unknown>;
  if (
    typeof lock['pid'] !== 'number' ||
    !Number.isInteger(lock['pid']) ||
    lock['pid'] <= 0 ||
    typeof lock['runId'] !== 'string' ||
    typeof lock['startedAt'] !== 'string' ||
    typeof lock['command'] !== 'string'
  ) {
    throw new MalformedLockError();
  }
  return value as LockInfo;
}

/**
 * Is the process that took this lock still running?
 *
 * `kill(pid, 0)` tests for existence without signalling. EPERM means the
 * process exists but belongs to someone else — still alive, still holding it.
 */
export function isProcessAlive(pid: number): boolean {
  if (!Number.isInteger(pid) || pid <= 0) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    return (err as NodeJS.ErrnoException).code === 'EPERM';
  }
}

/**
 * Is a process still running `runId`?
 *
 * Only if the lock exists, names that run, and its pid is alive. A run that
 * has no `finishedAt` but fails this check was killed, crashed, or lost its
 * machine: it is interrupted, not in progress. A lock naming another run
 * means that run took over, which also says nothing is running this one.
 */
export function isRunLive(
  cwd: string,
  runId: string,
  opts: { stateDir?: string; isAlive?: (pid: number) => boolean } = {},
): boolean {
  const lock = readLock(cwd, opts.stateDir ?? '.kalfa');
  if (!lock || lock.runId !== runId) return false;
  return (opts.isAlive ?? isProcessAlive)(lock.pid);
}

export interface AcquireOptions {
  runId: string;
  command: string;
  stateDir?: string;
  /** Take the lock even if a live process holds it. For `--force` only. */
  force?: boolean;
  /** Injection seam for tests. */
  isAlive?: (pid: number) => boolean;
}

/**
 * Take the lock, or throw with enough detail to act on.
 *
 * Returns a release function. Release is idempotent and never throws: a
 * failure to clean up must not mask the run's own outcome.
 */
export function acquireLock(cwd: string, opts: AcquireOptions): (() => void) & {
  readonly info: Readonly<LockInfo>;
  setRunId(runId: string): void;
} {
  const stateDir = opts.stateDir ?? '.kalfa';
  const alive = opts.isAlive ?? isProcessAlive;
  ensureStateDir(cwd, stateDir);

  const path = lockPath(cwd, stateDir);
  const info: LockInfo = {
    pid: process.pid,
    runId: opts.runId,
    startedAt: new Date().toISOString(),
    command: opts.command,
  };

  // The create is exclusive (`wx`): reading the lock and then writing it
  // leaves a window in which two runs started together both see no lock and
  // both write one. With `wx` exactly one create succeeds; the other sees
  // EEXIST and has to judge the lock that is actually on disk.
  if (!tryCreateLock(path, info)) {
    const existing = readLock(cwd, stateDir);
    if (existing && !opts.force && alive(existing.pid)) throw heldError(existing);

    // Stale, unreadable, or forced: remove it and try exactly once more. If
    // that create also hits EEXIST, another process took the lock in the
    // meantime — it won the race, and we must not replace its lock.
    removeLockFile(path);
    if (!tryCreateLock(path, info)) throw heldError(readLock(cwd, stateDir) ?? unreadableLock());
  }

  let released = false;
  const release = () => {
    if (released) return;
    released = true;
    try {
      // Only drop the lock if it is still ours — a --force takeover means
      // someone else owns it now, and releasing would free it wrongly.
      const current = readLock(cwd, stateDir);
      if (current?.pid === process.pid) unlinkSync(lockPath(cwd, stateDir));
    } catch {
      // A stale lock is recoverable; throwing here is not worth it.
    }
  };
  return Object.assign(release, {
    info,
    setRunId(runId: string): void {
      const current = readLock(cwd, stateDir);
      if (released || current?.pid !== info.pid || current.startedAt !== info.startedAt) {
        throw new Error('the run lock is no longer held by this invocation');
      }
      const temp = `${path}.${process.pid}.${randomUUID()}.tmp`;
      try {
        writeFileSync(temp, JSON.stringify({ ...info, runId }), { flag: 'wx' });
        renameSync(temp, path);
      } finally {
        removeTempFile(temp);
      }
    },
  });
}

/**
 * Create the lock file only if none exists. False on EEXIST; other errors throw.
 *
 * The lock must never be visible half-written. A plain `wx` write creates the
 * file empty and fills it afterwards, and a rival that hits EEXIST in between
 * reads an empty lock, judges it stale, removes it and takes the lock itself —
 * while this process goes on to finish its write and also believes it holds
 * it. So the JSON is written in full to a private temp file first and then
 * published with `link`, which, like `wx`, fails with EEXIST if the lock
 * exists, but makes the complete file appear in one step.
 */
function tryCreateLock(path: string, info: LockInfo): boolean {
  const content = JSON.stringify(info, null, 2);
  const temp = `${path}.${process.pid}.${randomUUID()}.tmp`;
  try {
    writeFileSync(temp, content, { encoding: 'utf8', flag: 'wx' });
    try {
      linkSync(temp, path);
      return true;
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      if (code === 'EEXIST') return false;
      // No fallback to a direct `wx` write: that would expose the empty,
      // half-written lock this function exists to hide (ADR 0024). A
      // filesystem that cannot `link` cannot hold the lock safely, so refuse.
      if (code === 'EPERM' || code === 'ENOTSUP' || code === 'ENOSYS' || code === 'EXDEV') {
        throw new Error(
          `cannot take the run lock at ${path}: this filesystem does not support hard links ` +
            `(${code}), which the lock needs to appear on disk only when complete`,
          { cause: err },
        );
      }
      throw err;
    }
  } finally {
    removeTempFile(temp);
  }
}

/**
 * Best-effort removal of the private temp file. Once `link` has published the
 * lock, the lock is held and the caller must get its release callback; when
 * publication failed, its error is the one worth reporting. A stray temp file
 * beside the lock is harmless either way, so a failed cleanup must not throw.
 */
function removeTempFile(temp: string): void {
  try {
    rmSync(temp, { force: true });
  } catch {
    // Left behind; nothing reads `run.lock.*.tmp`.
  }
}

/** Remove a lock being taken over. Already gone is fine — the retry decides. */
function removeLockFile(path: string): void {
  try {
    unlinkSync(path);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== 'ENOENT') throw err;
  }
}

/**
 * Stands in for a lock that exists but cannot be parsed when we must report
 * it — the winner of a race may not have finished writing it yet.
 */
function unreadableLock(): LockInfo {
  return { pid: 0, runId: 'unknown', startedAt: 'unknown', command: 'unknown' };
}

function heldError(existing: LockInfo): LockError {
  return new LockError(
    `another kalfa run is already active in this repository:\n` +
      `  run ${existing.runId}, pid ${existing.pid}, started ${existing.startedAt}\n` +
      `Two runs in one working tree corrupt each other's commits and state.\n` +
      `Wait for it, stop that process, or pass --force if you are certain it is gone.`,
    existing,
  );
}
