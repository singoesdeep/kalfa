import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { acquireLock, LockError, readLock } from '../src/state/lock.js';
import { ensureStateDir } from '../src/state/dir.js';

/**
 * SPEC R3: the lock used to be read and then written with a plain
 * writeFileSync, so a lock another process created in between was silently
 * replaced and both runs went ahead. Racing real processes is flaky, so the
 * window is opened deterministically: `unlinkSync` is wrapped so that, right
 * after acquireLock removes a stale lock, a "winner" writes its own lock —
 * exactly what a second run taking the same stale lock would do.
 */

const hooks = vi.hoisted(() => ({ afterUnlink: undefined as undefined | ((path: string) => void) }));

vi.mock('node:fs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:fs')>();
  const unlinkSync = (path: Parameters<typeof actual.unlinkSync>[0]): void => {
    actual.unlinkSync(path);
    const hook = hooks.afterUnlink;
    hooks.afterUnlink = undefined;
    hook?.(String(path));
  };
  return { ...actual, default: { ...actual, unlinkSync }, unlinkSync };
});

let dir: string;
const lockFile = (): string => join(dir, '.kalfa', 'run.lock');
const writeLock = (runId: string, pid: number): void =>
  writeFileSync(lockFile(), JSON.stringify({ pid, runId, startedAt: 'x', command: 'kalfa run' }), 'utf8');

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'kalfa-lockx-'));
  ensureStateDir(dir);
});

afterEach(() => {
  hooks.afterUnlink = undefined;
  rmSync(dir, { recursive: true, force: true });
});

describe('acquireLock takes the lock with an exclusive create', () => {
  it('does not overwrite a lock that appears between the stale check and the create', () => {
    writeLock('dead', 999999);
    hooks.afterUnlink = () => writeLock('winner', 424242);

    let thrown: unknown;
    try {
      acquireLock(dir, { runId: 'r2', command: 'kalfa run', isAlive: (pid) => pid === 424242 });
    } catch (err) {
      thrown = err;
    }

    expect(thrown).toBeInstanceOf(LockError);
    expect((thrown as LockError).held.runId).toBe('winner');
    expect((thrown as LockError).message).toContain('\n  run winner, pid 424242, started x\n');
    expect(readLock(dir)?.runId).toBe('winner');
  });

  it('does not overwrite a lock that appears after a forced removal either', () => {
    writeLock('r1', 111111);
    hooks.afterUnlink = () => writeLock('winner', 424242);

    expect(() =>
      acquireLock(dir, { runId: 'r2', command: 'kalfa run', force: true, isAlive: () => true }),
    ).toThrow(LockError);
    expect(readLock(dir)?.runId).toBe('winner');
  });

  it('reports a winner whose lock cannot be parsed yet without overwriting it', () => {
    writeFileSync(lockFile(), 'not json', 'utf8');
    hooks.afterUnlink = (path) => writeFileSync(path, '', 'utf8');

    let thrown: unknown;
    try {
      acquireLock(dir, { runId: 'r2', command: 'kalfa run', isAlive: () => false });
    } catch (err) {
      thrown = err;
    }

    expect(thrown).toBeInstanceOf(LockError);
    expect((thrown as LockError).held.runId).toBe('unknown');
    expect(readLock(dir)).toBeUndefined();
  });

  it('still takes over a stale lock when no one races it', () => {
    writeLock('dead', 999999);
    acquireLock(dir, { runId: 'r2', command: 'kalfa run', isAlive: () => false });
    expect(readLock(dir)?.runId).toBe('r2');
    expect(readLock(dir)?.pid).toBe(process.pid);
  });
});
