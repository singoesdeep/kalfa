import { mkdtempSync, readdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { acquireLock, LockError, readLock } from '../src/state/lock.js';
import { ensureStateDir } from '../src/state/dir.js';

/**
 * Finding 20261203-124337:R3:1: a `wx` write creates the lock file empty and
 * fills it afterwards. A second run that hit EEXIST in that window read the
 * empty lock, judged it stale, removed it and took the lock — and the first
 * run then finished its write and returned too. Both held the lock.
 *
 * Racing real processes is flaky, so `writeFileSync` is modelled as the two
 * steps it really is — create the file, then write its bytes — and a rival
 * `acquireLock` runs between them, exactly once.
 */

const hooks = vi.hoisted(() => ({
  betweenCreateAndWrite: undefined as undefined | (() => void),
  /** Only paths matching this are paused; undefined pauses any `wx` write. */
  pauseOnly: undefined as undefined | ((path: string) => boolean),
  /** When set, `linkSync` fails with this code, as on a filesystem without hard links. */
  linkErrorCode: undefined as undefined | string,
  /** When set, `rmSync` of the lock's temp file fails with this code. */
  rmTempErrorCode: undefined as undefined | string,
}));

vi.mock('node:fs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:fs')>();
  const writeFileSync = ((...args: Parameters<typeof actual.writeFileSync>): void => {
    const [path, data, options] = args;
    const flag = typeof options === 'object' && options !== null ? options.flag : undefined;
    const hook = hooks.betweenCreateAndWrite;
    if (!hook || flag !== 'wx' || typeof path !== 'string') return actual.writeFileSync(...args);
    if (hooks.pauseOnly && !hooks.pauseOnly(path)) return actual.writeFileSync(...args);
    hooks.betweenCreateAndWrite = undefined;
    // Step one: the exclusive create, leaving an empty file on disk.
    actual.closeSync(actual.openSync(path, 'wx'));
    hook();
    // Step two: the bytes land in the file this call created.
    actual.writeFileSync(path, data, { encoding: 'utf8' });
  }) as typeof actual.writeFileSync;
  const linkSync = ((...args: Parameters<typeof actual.linkSync>): void => {
    const code = hooks.linkErrorCode;
    if (code) throw Object.assign(new Error(`${code}: link not supported`), { code });
    actual.linkSync(...args);
  }) as typeof actual.linkSync;
  const rmSync = ((...args: Parameters<typeof actual.rmSync>): void => {
    const code = hooks.rmTempErrorCode;
    const [path] = args;
    if (code && typeof path === 'string' && path.endsWith('.tmp')) {
      throw Object.assign(new Error(`${code}: cannot remove ${path}`), { code });
    }
    actual.rmSync(...args);
  }) as typeof actual.rmSync;
  return {
    ...actual,
    default: { ...actual, writeFileSync, linkSync, rmSync },
    writeFileSync,
    linkSync,
    rmSync,
  };
});

let dir: string;

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'kalfa-lockpw-'));
  ensureStateDir(dir);
});

afterEach(() => {
  hooks.betweenCreateAndWrite = undefined;
  hooks.pauseOnly = undefined;
  hooks.linkErrorCode = undefined;
  hooks.rmTempErrorCode = undefined;
  rmSync(dir, { recursive: true, force: true });
});

describe('acquireLock never exposes a half-written lock', () => {
  it('lets only one of two runs take the lock when the second arrives mid-write', () => {
    // Both "runs" are this process, so the lock's pid is alive for both.
    const isAlive = (pid: number): boolean => pid === process.pid;
    let rival: unknown;
    hooks.betweenCreateAndWrite = () => {
      try {
        rival = acquireLock(dir, { runId: 'rival', command: 'kalfa run', isAlive });
      } catch (err) {
        rival = err;
      }
    };

    let first: unknown;
    try {
      first = acquireLock(dir, { runId: 'first', command: 'kalfa run', isAlive });
    } catch (err) {
      first = err;
    }

    const outcomes = [first, rival];
    const winners = outcomes.filter((o) => typeof o === 'function');
    const losers = outcomes.filter((o) => o instanceof LockError);
    expect(winners).toHaveLength(1);
    expect(losers).toHaveLength(1);

    // The lock on disk belongs to the one run that returned successfully.
    const winnerRunId = first === winners[0] ? 'first' : 'rival';
    expect(readLock(dir)?.runId).toBe(winnerRunId);
    expect((losers[0] as LockError).held.runId).toBe(winnerRunId);
  });

  it.each(['EPERM', 'ENOTSUP', 'ENOSYS', 'EXDEV'])(
    'never lets two runs both take the lock when hard links fail with %s',
    (code) => {
      // Without hard links there is no way to publish the lock whole. A
      // fallback to a direct `wx` write would expose the empty file again:
      // pause exactly that write (not the temp file's) and race a rival in.
      hooks.linkErrorCode = code;
      hooks.pauseOnly = (path) => path.endsWith('run.lock');
      const isAlive = (pid: number): boolean => pid === process.pid;
      let rival: unknown;
      hooks.betweenCreateAndWrite = () => {
        try {
          rival = acquireLock(dir, { runId: 'rival', command: 'kalfa run', isAlive });
        } catch (err) {
          rival = err;
        }
      };

      let first: unknown;
      try {
        first = acquireLock(dir, { runId: 'first', command: 'kalfa run', isAlive });
      } catch (err) {
        first = err;
      }

      const winners = [first, rival].filter((o) => typeof o === 'function');
      expect(winners.length).toBeLessThanOrEqual(1);
      // Acquisition fails outright, naming the cause, rather than racing.
      expect(first).toBeInstanceOf(Error);
      expect((first as Error).message).toContain(code);
      expect((first as Error).message).toMatch(/hard links/);
      expect(readLock(dir)).toBeUndefined();
      expect(readdirSync(join(dir, '.kalfa')).filter((f) => f.startsWith('run.lock'))).toEqual([]);
    },
  );

  // Review finding 20261203-134720:F1.8:1: once `link` has published the lock,
  // a failure to delete the temp file threw out of `acquireLock`, leaving a
  // live-pid lock on disk with no release callback to drop it.
  it('still returns a working release when the temp file cannot be removed after publishing', () => {
    hooks.rmTempErrorCode = 'EBUSY';
    const release = acquireLock(dir, { runId: 'r1', command: 'kalfa run', isAlive: () => false });

    expect(typeof release).toBe('function');
    expect(readLock(dir)?.runId).toBe('r1');
    release();
    expect(readLock(dir)).toBeUndefined();
  });

  it('reports the hard-link failure, not the temp-file cleanup failure', () => {
    hooks.linkErrorCode = 'ENOTSUP';
    hooks.rmTempErrorCode = 'EBUSY';

    expect(() => acquireLock(dir, { runId: 'r1', command: 'kalfa run', isAlive: () => false })).toThrow(
      /hard links \(ENOTSUP\)/,
    );
    expect(readLock(dir)).toBeUndefined();
  });

  it('leaves no temp files beside the lock', async () => {
    acquireLock(dir, { runId: 'r1', command: 'kalfa run', isAlive: () => false });
    const { readdirSync } = await import('node:fs');
    expect(readdirSync(join(dir, '.kalfa')).filter((f) => f.startsWith('run.lock'))).toEqual(['run.lock']);
  });
});

