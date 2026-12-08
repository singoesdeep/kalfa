import { closeSync, openSync, readFileSync, renameSync, rmSync, statSync, writeFileSync, writeSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { formatValidationErrors } from '../plan/generate.js';
import { ensureStateDir, STATE_DIR } from '../state/dir.js';
import { QUEUE_FILE, QueueSchema, type Queue } from './schema.js';

/** A queue file that cannot be read or does not validate. It is never rewritten. */
export class QueueFileError extends Error {
  constructor(
    message: string,
    readonly path: string,
  ) {
    super(message);
    this.name = 'QueueFileError';
  }
}

export function queuePath(cwd: string): string {
  return resolve(cwd, QUEUE_FILE);
}

/** Reads and validates the queue file. A missing file is an empty queue. */
export function readQueue(cwd: string): Queue {
  const path = queuePath(cwd);
  let text: string;
  try {
    text = readFileSync(path, 'utf8');
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return { version: 1, goals: [] };
    throw new QueueFileError(`cannot read ${path}: ${(err as Error).message}`, path);
  }
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch (err) {
    throw new QueueFileError(`${path} is not valid JSON: ${(err as Error).message}`, path);
  }
  const parsed = QueueSchema.safeParse(raw);
  if (!parsed.success) {
    throw new QueueFileError(`${path} is not a valid queue file:\n${formatValidationErrors(parsed.error)}`, path);
  }
  return parsed.data;
}

/** Writes the queue atomically: a temp file next to it, then a rename. */
export function writeQueue(cwd: string, queue: Queue): void {
  const path = queuePath(cwd);
  const valid = QueueSchema.parse(queue);
  const tmp = join(cwd, `${QUEUE_FILE}.${process.pid}.tmp`);
  try {
    writeFileSync(tmp, `${JSON.stringify(valid, null, 2)}\n`, 'utf8');
    renameSync(tmp, path);
  } catch (err) {
    rmSync(tmp, { force: true });
    throw err;
  }
}

/**
 * `G` + one more than the highest existing number; `G1` for an empty queue.
 * The schema allows any number of digits, so the numbers are compared as
 * BigInt: a Number loses precision above 2^53 and would repeat an id.
 */
export function nextGoalId(queue: Queue): string {
  const highest = queue.goals.reduce((max, goal) => {
    const n = BigInt(goal.id.slice(1));
    return n > max ? n : max;
  }, 0n);
  return `G${highest + 1n}`;
}

/** The lock every queue edit holds from its read to its rename: `.kalfa/queue.lock`, holding the owner's pid. */
export function queueLockPath(cwd: string): string {
  return resolve(cwd, STATE_DIR, 'queue.lock');
}

/** How long a queue edit waits for another one to finish before giving up. */
export const QUEUE_LOCK_TIMEOUT_MS = 10_000;
const QUEUE_LOCK_RETRY_MS = 25;

/**
 * Runs `body` (a read, a check, a mutation and a write of the queue) while
 * holding the queue lock, so two edits never interleave. The lock is a file
 * created exclusively; a lock whose recorded pid is no longer running is
 * stale and is taken over. Waits up to `QUEUE_LOCK_TIMEOUT_MS`, then throws.
 */
export function withQueueLock<T>(cwd: string, body: () => T): T {
  ensureStateDir(cwd);
  const path = queueLockPath(cwd);
  const deadline = Date.now() + QUEUE_LOCK_TIMEOUT_MS;
  for (;;) {
    let fd: number | undefined;
    try {
      fd = openSync(path, 'wx');
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== 'EEXIST') throw err;
    }
    if (fd !== undefined) {
      try {
        writeSync(fd, `${process.pid}\n`);
      } finally {
        closeSync(fd);
      }
      try {
        return body();
      } finally {
        rmSync(path, { force: true });
      }
    }
    const holder = lockHolder(path);
    // Released between the create and the read: retry the create, and remove nothing.
    if (holder.missing) continue;
    if (holder.stale) {
      // Re-read just before removing, so a lock a live process took in between is left alone.
      // Only a lock whose text was read and judged stale both times is removed: a missing
      // file is a normal release, and removing "it" could delete a lock created since.
      const again = lockHolder(path);
      if (!again.missing && again.stale && again.text === holder.text) rmSync(path, { force: true });
      continue;
    }
    if (Date.now() >= deadline) {
      throw new Error(`the queue is locked by another kalfa queue command (${holder.text.trim() ? `pid ${holder.text.trim()}` : 'unknown pid'}); ` +
        `try again, or remove ${path} if no such process is running`);
    }
    sleepSync(QUEUE_LOCK_RETRY_MS);
  }
}

/**
 * The lock file's text and whether its owner is gone. An unreadable pid counts as stale once the
 * file is older than the timeout. A file that is not there is `missing`: its holder released it.
 */
function lockHolder(path: string): { missing: boolean; text: string; stale: boolean } {
  let text: string;
  try {
    text = readFileSync(path, 'utf8');
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return { missing: true, text: '', stale: false }; // released: retry now
    throw err;
  }
  const pid = Number(text.trim());
  if (!Number.isInteger(pid) || pid <= 0) {
    let age = 0;
    try {
      age = Date.now() - statSync(path).mtimeMs;
    } catch {
      age = 0;
    }
    return { missing: false, text, stale: age > QUEUE_LOCK_TIMEOUT_MS };
  }
  return { missing: false, text, stale: !processAlive(pid) };
}

function processAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    return (err as NodeJS.ErrnoException).code === 'EPERM';
  }
}

function sleepSync(ms: number): void {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}
