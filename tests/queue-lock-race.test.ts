import { closeSync, existsSync, mkdtempSync, openSync, readFileSync, rmSync, writeFileSync, writeSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ensureStateDir } from '../src/state/dir.js';
import { queueLockPath, withQueueLock } from '../src/queue/file.js';

/**
 * Finding 20261208-123741:F1.3:1. A waiter that found the queue lock missing
 * (an ordinary release) treated it as stale, re-read it, and then removed
 * "it" with `rmSync`. A lock another edit created between that re-read and
 * the `rmSync` was deleted while live, and both edits ran at once. Racing
 * real processes is flaky, so the window is opened deterministically:
 * `readFileSync` is wrapped so the other edits act around the waiter's reads.
 */

const hooks = vi.hoisted(() => ({
  beforeRead: undefined as undefined | ((path: string) => void),
  afterMissingRead: undefined as undefined | ((path: string) => void),
}));

vi.mock('node:fs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:fs')>();
  const readFileSync = ((...args: Parameters<typeof actual.readFileSync>) => {
    hooks.beforeRead?.(String(args[0]));
    try {
      return actual.readFileSync(...args);
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === 'ENOENT') hooks.afterMissingRead?.(String(args[0]));
      throw err;
    }
  }) as typeof actual.readFileSync;
  return { ...actual, default: { ...actual, readFileSync }, readFileSync };
});

let dir: string;

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'kalfa-qlockrace-'));
  ensureStateDir(dir);
});

afterEach(() => {
  hooks.beforeRead = undefined;
  hooks.afterMissingRead = undefined;
  rmSync(dir, { recursive: true, force: true });
});

describe('withQueueLock when the lock is released while a waiter reads it', () => {
  it('never removes a lock another edit created after the release, so two edits do not run at once', () => {
    const lock = queueLockPath(dir);
    // Edit A holds the lock under a live pid (this process), so the waiter's exclusive create fails.
    writeFileSync(lock, `${process.pid}\n`, 'utf8');

    // A finishes and releases the lock just before the waiter's first read of it.
    let releasedA = false;
    hooks.beforeRead = (path) => {
      if (path !== lock || releasedA) return;
      releasedA = true;
      rmSync(lock);
    };
    // After the second read of the missing lock, edit C takes the lock with its own exclusive create.
    const cText = `${process.pid}\nC\n`;
    let missingReads = 0;
    let cHolds = false;
    hooks.afterMissingRead = (path) => {
      if (path !== lock) return;
      missingReads += 1;
      if (missingReads !== 2) return;
      const fd = openSync(lock, 'wx');
      writeSync(fd, cText);
      closeSync(fd);
      cHolds = true;
    };

    let bodyRanWhileCHolds = false;
    let cLockGone = false;
    const result = withQueueLock(dir, () => {
      hooks.beforeRead = undefined;
      hooks.afterMissingRead = undefined;
      bodyRanWhileCHolds = cHolds;
      cLockGone = cHolds && (!existsSync(lock) || readFileSync(lock, 'utf8') !== cText);
      return 'edited';
    });

    expect(result).toBe('edited');
    expect(releasedA).toBe(true);
    expect(cLockGone).toBe(false);
    expect(bodyRanWhileCHolds).toBe(false);
  });
});
