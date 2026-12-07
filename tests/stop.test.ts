import { copyFileSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  descendantsOf,
  executeKillPlan,
  parseProcessTable,
  posixKillPlan,
  stopRun,
  systemTreeKill,
  treeKillPlan,
  windowsKillPlan,
  TreeKillError,
  type KillEffects,
  type TreeKill,
} from '../src/runner/stop.js';
import { readChains, saveChain, type ChainState } from '../src/auto/state.js';
import { requestAutoStop, watchAutoStop } from '../src/auto/stop.js';
import { ensureStateDir } from '../src/state/dir.js';
import { acquireLock, type LockInfo } from '../src/state/lock.js';
import { readRunRecord } from '../src/state/store.js';

/**
 * W2, part 2: `kalfa stop`. Every liveness check, kill and clock here is
 * injected. The fixture lock names pid 45632, a real number that may belong to
 * an unrelated process on this machine: nothing here may signal or inspect it.
 */

const FIXTURES = fileURLToPath(new URL('./fixtures/state/', import.meta.url));
const RUN_ID = '20261201-152808';
const PID = 45632;
const FIXED = new Date('2026-12-02T08:00:00.000Z');

let dir: string;
const statePath = (): string => join(dir, '.kalfa', 'state.json');
const lockPath = (): string => join(dir, '.kalfa', 'run.lock');
const journalEvents = (): Array<Record<string, unknown>> => {
  const path = join(dir, '.kalfa', 'journal.jsonl');
  if (!existsSync(path)) return [];
  return readFileSync(path, 'utf8')
    .split('\n')
    .filter((l) => l.trim())
    .map((l) => JSON.parse(l) as Record<string, unknown>);
};

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'kalfa-stop-'));
  ensureStateDir(dir);
  copyFileSync(join(FIXTURES, 'interrupted-run.state.json'), statePath());
  copyFileSync(join(FIXTURES, 'stale.run.lock'), lockPath());
});

afterEach(() => {
  rmSync(dir, { recursive: true, force: true });
});

/** A fake process table: `kill` marks the pid dead unless told otherwise. */
function fakeProcess(opts: { survives?: boolean; onKill?: () => void } = {}) {
  let alive = true;
  const killed: number[] = [];
  const checked: number[] = [];
  const treeKill: TreeKill = {
    async kill(pid) {
      killed.push(pid);
      opts.onKill?.();
      if (!opts.survives) alive = false;
    },
  };
  const isAlive = (pid: number): boolean => {
    checked.push(pid);
    return pid === PID && alive;
  };
  return { treeKill, isAlive, killed, checked };
}

async function stop(
  p: { treeKill: TreeKill; isAlive: (pid: number) => boolean },
  extra: { confirmAttempts?: number } = {},
): Promise<{ code: number; out: string; sleeps: number[] }> {
  let out = '';
  const sleeps: number[] = [];
  const code = await stopRun({
    cwd: dir,
    treeKill: p.treeKill,
    isAlive: p.isAlive,
    now: () => FIXED,
    sleep: async (ms) => void sleeps.push(ms),
    write: (text) => void (out += text),
    ...extra,
  });
  return { code, out, sleeps };
}

describe('kalfa stop with nothing running', () => {
  it('with no lock, says nothing is running, exits 0 and kills nothing', async () => {
    rmSync(lockPath());
    const p = fakeProcess();
    const { code, out } = await stop(p);
    expect(code).toBe(0);
    expect(out).toContain('nothing is running');
    expect(p.killed).toEqual([]);
    expect(journalEvents()).toEqual([]);
  });

  it('with a dead pid, says so, exits 0, kills nothing and leaves the lock and state alone', async () => {
    const before = readFileSync(statePath(), 'utf8');
    const kills: number[] = [];
    const { code, out } = await stop({
      treeKill: { kill: async (pid) => void kills.push(pid) },
      isAlive: () => false,
    });
    expect(code).toBe(0);
    expect(out).toContain('nothing is running');
    expect(out).toContain(`pid ${PID}`);
    expect(kills).toEqual([]);
    expect(existsSync(lockPath())).toBe(true);
    expect(readFileSync(statePath(), 'utf8')).toBe(before);
    expect(journalEvents()).toEqual([]);
  });
});

describe('kalfa stop with a live run', () => {
  it('tree-kills the lock pid, journals run_stopped, removes the lock and keeps finishedAt unset', async () => {
    const p = fakeProcess();
    const { code, out } = await stop(p);

    expect(code).toBe(0);
    expect(p.killed).toEqual([PID]);
    expect(p.checked.every((pid) => pid === PID)).toBe(true);
    expect(existsSync(lockPath())).toBe(false);

    const events = journalEvents();
    expect(events).toHaveLength(1);
    expect(events[0]).toMatchObject({
      type: 'run_stopped',
      runId: RUN_ID,
      at: FIXED.toISOString(),
      pid: PID,
      confirmedDead: true,
      lockRemoved: true,
      interrupted: ['R1', 'R5'],
    });

    const run = readRunRecord(dir);
    expect(run?.runId).toBe(RUN_ID);
    expect(run?.finishedAt).toBeUndefined();

    expect(out).toContain(`stopped run ${RUN_ID}`);
    expect(out).toContain('2 task(s) interrupted: R1, R5');
    expect(out).toContain(`kalfa run --run-id ${RUN_ID}`);
    expect(out).toContain('lock removed');
  });

  it('leaves the lock and says so when the pid survives the kill, and exits non-zero', async () => {
    const p = fakeProcess({ survives: true });
    const { code, out, sleeps } = await stop(p, { confirmAttempts: 3 });

    expect(code).toBe(1);
    expect(p.killed).toEqual([PID]);
    expect(sleeps).toHaveLength(2);
    expect(existsSync(lockPath())).toBe(true);
    expect(out).toContain(`could not stop run ${RUN_ID}`);
    expect(out).not.toContain('stopped run');
    expect(out).toContain('still alive');
    expect(out).toContain('left in place');
    expect(out).toContain(`kalfa run --run-id ${RUN_ID}`);
    expect(journalEvents()[0]).toMatchObject({ type: 'run_stopped', confirmedDead: false, lockRemoved: false });
    expect(readRunRecord(dir)?.finishedAt).toBeUndefined();
  });

  it('confirms death on a later re-check and then removes the lock', async () => {
    let checks = 0;
    const kills: number[] = [];
    const { code } = await stop({
      treeKill: { kill: async (pid) => void kills.push(pid) },
      // Alive at the start, and for the first re-check after the kill.
      isAlive: () => (checks += 1) <= 2,
    });
    expect(code).toBe(0);
    expect(kills).toEqual([PID]);
    expect(existsSync(lockPath())).toBe(false);
  });

  it('leaves the lock when another run took it over during the stop', async () => {
    const p = fakeProcess({
      onKill: () =>
        writeFileSync(
          lockPath(),
          JSON.stringify({ pid: PID, runId: 'other-run', startedAt: FIXED.toISOString(), command: 'kalfa run' }),
          'utf8',
        ),
    });
    const { code, out } = await stop(p);
    expect(code).toBe(0);
    expect(existsSync(lockPath())).toBe(true);
    expect(JSON.parse(readFileSync(lockPath(), 'utf8')).runId).toBe('other-run');
    expect(out).toContain('lock changed');
    expect(out).toContain('left in place');
    expect(journalEvents()[0]).toMatchObject({ confirmedDead: true, lockRemoved: false });
  });

  it('says the lock was already released when the runner removed it on its way out', async () => {
    const p = fakeProcess({ onKill: () => rmSync(lockPath()) });
    const { code, out } = await stop(p);
    expect(code).toBe(0);
    expect(out).toContain('lock was already released');
    expect(out).not.toContain('left in place');
    expect(journalEvents()[0]).toMatchObject({ confirmedDead: true, lockRemoved: false });
  });

  it('leaves the lock when its pid changed during the stop', async () => {
    const p = fakeProcess({
      onKill: () =>
        writeFileSync(
          lockPath(),
          JSON.stringify({ pid: 999999, runId: RUN_ID, startedAt: FIXED.toISOString(), command: 'kalfa run' }),
          'utf8',
        ),
    });
    const { out } = await stop(p);
    expect(existsSync(lockPath())).toBe(true);
    expect(out).toContain('left in place');
  });

  it('still re-checks, journals and reports when the tree kill throws', async () => {
    const { code, out } = await stop({
      treeKill: {
        kill: async () => {
          throw new Error('access denied');
        },
      },
      isAlive: () => true,
    }, { confirmAttempts: 1 });
    expect(code).toBe(1);
    expect(out).toContain('access denied');
    expect(existsSync(lockPath())).toBe(true);
    expect(journalEvents()[0]).toMatchObject({ type: 'run_stopped', killError: 'access denied' });
  });

  it('exits non-zero and says so when the runner died but the tree kill was incomplete', async () => {
    let alive = true;
    const { code, out } = await stop({
      treeKill: {
        kill: async () => {
          alive = false;
          throw new TreeKillError(['SIGKILL to pid 7 failed: EPERM']);
        },
      },
      isAlive: () => alive,
    });
    expect(code).toBe(1);
    expect(out).toContain(`stopped run ${RUN_ID}`);
    expect(out).toContain('did not fully succeed');
    expect(out).toContain('SIGKILL to pid 7 failed: EPERM');
    expect(out).toContain(`kalfa run --run-id ${RUN_ID}`);
    // Lock cleanup follows the root's confirmed death alone.
    expect(existsSync(lockPath())).toBe(false);
    expect(journalEvents()[0]).toMatchObject({
      type: 'run_stopped',
      confirmedDead: true,
      lockRemoved: true,
      killError: 'tree kill incomplete: SIGKILL to pid 7 failed: EPERM',
    });
    expect(readRunRecord(dir)?.finishedAt).toBeUndefined();
  });

  it('reports the interrupted count as unknown when there is no state for the run', async () => {
    rmSync(statePath());
    const { code, out } = await stop(fakeProcess());
    expect(code).toBe(0);
    expect(out).toContain('interrupted tasks: unknown');
    expect(out).toContain(`kalfa run --run-id ${RUN_ID}`);
  });

  it('counts zero interrupted tasks when none is running', async () => {
    const state = JSON.parse(readFileSync(statePath(), 'utf8'));
    for (const task of Object.values(state.tasks) as Array<{ status: string }>) {
      if (task.status === 'running') task.status = 'pending';
    }
    writeFileSync(statePath(), JSON.stringify(state), 'utf8');
    const { out } = await stop(fakeProcess());
    expect(out).toContain('0 task(s) interrupted\n');
  });
});

describe('kalfa stop with a stale autopilot lock', () => {
  const autoLock = (): LockInfo => {
    const info: LockInfo = {
      pid: PID,
      runId: RUN_ID,
      startedAt: '2026-12-01T12:28:08.421Z',
      command: 'kalfa auto',
    };
    writeFileSync(lockPath(), JSON.stringify(info, null, 2));
    return info;
  };

  it('does not suggest resuming a chain whose dead owner recorded no interruption', async () => {
    // Autopilot saved a terminal result and died without releasing its lock:
    // no stop was ever acknowledged, so there is nothing to resume.
    autoLock();
    const ended: ChainState = {
      chainId: RUN_ID,
      startedAt: '2026-12-01T12:28:08.421Z',
      settings: { fix_severity: 'major', max_rounds: 6, stall_rounds: 2, max_cost_usd: null },
      maxFindingsPerTask: 5,
      branchTemplate: 'kalfa/{runId}',
      baseCommit: 'a'.repeat(40),
      planPath: 'kalfa.plan.json',
      runs: [{
        runId: RUN_ID,
        branch: `kalfa/${RUN_ID}`,
        startPoint: 'a'.repeat(40),
        worktree: join(dir, 'wt'),
        status: 'finished',
        costUsd: 0,
        done: 1,
        blocked: [],
        protected: [],
        raised: 0,
        fixed: 0,
        rejected: 0,
        open: { blocker: 0, major: 0, minor: 0 },
        openAtThreshold: 0,
        openIds: [],
      }],
      residual: [],
      phase: 'ended',
      endReason: 'converged',
    };
    saveChain(dir, ended);
    expect(readChains(dir)).toEqual([ended]);
    const kills: number[] = [];
    const { code, out } = await stop({
      treeKill: { kill: async (pid) => void kills.push(pid) },
      isAlive: () => false,
    });
    expect(code).toBe(1);
    expect(out).toContain('stale lock');
    expect(out).toContain(`pid ${PID}`);
    expect(out).toContain('see: kalfa status');
    expect(out).not.toContain('resume with');
    expect(kills).toEqual([]);
    expect(existsSync(lockPath())).toBe(true);
    expect(journalEvents()).toEqual([]);
    expect(readChains(dir)).toEqual([ended]);
  });

  it('suggests resuming when the dead owner acknowledged a stop before leaving its lock', async () => {
    const info = autoLock();
    requestAutoStop(dir, '.kalfa', info, FIXED);
    const watch = watchAutoStop(dir, '.kalfa', info);
    watch.close(true);
    const { code, out } = await stop({
      treeKill: { kill: async () => { throw new Error('a dead owner is never tree-killed'); } },
      isAlive: () => false,
    });
    expect(code).toBe(0);
    expect(out).toContain('nothing is running');
    expect(out).toContain('resume with: kalfa auto --resume');
    expect(out).not.toContain('stale lock');
  });
});

describe('kalfa stop with a live autopilot owner', () => {
  it('reports the saved checkpoint to every stop waiting on the same owner', async () => {
    rmSync(lockPath());
    const release = acquireLock(dir, { runId: RUN_ID, command: 'kalfa auto' });
    const watch = watchAutoStop(dir, '.kalfa', release.info);
    let sleeps = 0;
    const stopper = (): { run: Promise<number>; out: () => string } => {
      let out = '';
      const run = stopRun({
        cwd: dir,
        treeKill: { kill: async () => { throw new Error('autopilot is never tree-killed'); } },
        isAlive: () => true,
        now: () => FIXED,
        // Both callers have requested a stop before the owner saves its interruption and releases.
        sleep: async () => {
          sleeps += 1;
          if (sleeps === 2) {
            watch.check();
            expect(watch.signal.aborted).toBe(true);
            watch.close(true);
            release();
          }
        },
        write: (text) => void (out += text),
      });
      return { run, out: () => out };
    };
    try {
      const first = stopper();
      const second = stopper();
      expect(await Promise.all([first.run, second.run])).toEqual([0, 0]);
      for (const out of [first.out(), second.out()]) {
        expect(out).toContain(`stopped autopilot (pid ${process.pid})`);
        expect(out).toContain('resume with: kalfa auto --resume');
        expect(out).not.toContain('without recording an interruption');
      }
    } finally {
      watch.close();
      release();
    }
  });
});

describe('tree-kill plans, built without executing anything', () => {
  it('Windows uses taskkill /PID <pid> /T /F', () => {
    expect(windowsKillPlan(4242)).toEqual([
      { kind: 'exec', command: 'taskkill', args: ['/PID', '4242', '/T', '/F'] },
    ]);
    expect(treeKillPlan(4242, 'win32', [1, 2, 3])).toEqual(windowsKillPlan(4242));
  });

  it('POSIX sends SIGTERM to each descendant and the root, waits the grace period, then SIGKILL', () => {
    const plan = posixKillPlan(100, [101, 102, 103], 3000);
    expect(plan).toEqual([
      { kind: 'signal', pids: [103, 102, 101, 100], signal: 'SIGTERM' },
      { kind: 'wait', ms: 3000 },
      { kind: 'signal', pids: [103, 102, 101, 100], signal: 'SIGKILL' },
    ]);
    expect(treeKillPlan(100, 'linux', [101], 10)).toEqual(posixKillPlan(100, [101], 10));
    expect(treeKillPlan(100, 'darwin', [], 10)[0]).toEqual({ kind: 'signal', pids: [100], signal: 'SIGTERM' });
  });

  it('finds every descendant from a ps table and ignores unrelated processes', () => {
    const table = parseProcessTable(
      ['    1     0', '  100     1', '  101   100', '  102   101', '  103   100', '  200     1', '  201   200', 'garbage', ''].join(
        '\n',
      ),
    );
    expect(table).toContainEqual([102, 101]);
    expect(descendantsOf(100, table).sort()).toEqual([101, 102, 103]);
    expect(descendantsOf(999, table)).toEqual([]);
  });

  it('executes steps in order through injected effects', async () => {
    const log: string[] = [];
    const effects: KillEffects = {
      exec: (command, args) => (log.push(`exec ${command} ${args.join(' ')}`), { status: 0 }),
      signal: (pid, signal) => (log.push(`${signal} ${pid}`), 'sent'),
      sleep: async (ms) => void log.push(`wait ${ms}`),
    };
    await executeKillPlan(posixKillPlan(10, [11], 50), effects);
    await executeKillPlan(windowsKillPlan(10), effects);
    expect(log).toEqual([
      'SIGTERM 11',
      'SIGTERM 10',
      'wait 50',
      'SIGKILL 11',
      'SIGKILL 10',
      'exec taskkill /PID 10 /T /F',
    ]);
  });

  it('systemTreeKill on Windows runs exactly taskkill and never lists processes', async () => {
    const log: string[] = [];
    let listed = 0;
    const kill = systemTreeKill('win32', 50, {
      effects: {
        exec: (command, args) => (log.push(`exec ${command} ${args.join(' ')}`), { status: 0 }),
        signal: (pid, signal) => (log.push(`${signal} ${pid}`), 'sent'),
        sleep: async (ms) => void log.push(`wait ${ms}`),
      },
      list: () => {
        listed += 1;
        return '';
      },
    });
    await kill.kill(4242);
    expect(log).toEqual(['exec taskkill /PID 4242 /T /F']);
    expect(listed).toBe(0);
  });

  it('systemTreeKill on POSIX signals descendants from the process table, waits, then SIGKILLs', async () => {
    const log: string[] = [];
    const effects: KillEffects = {
      exec: (command) => (log.push(`exec ${command}`), { status: 0 }),
      signal: (pid, signal) => (log.push(`${signal} ${pid}`), 'sent'),
      sleep: async (ms) => void log.push(`wait ${ms}`),
    };
    await systemTreeKill('linux', 75, {
      effects,
      list: () => ['  100 1', '  101 100', '  102 101', '  300 1'].join('\n'),
    }).kill(100);
    expect(log).toEqual([
      'SIGTERM 102',
      'SIGTERM 101',
      'SIGTERM 100',
      'wait 75',
      'SIGKILL 102',
      'SIGKILL 101',
      'SIGKILL 100',
    ]);

    log.length = 0;
    const listFails = systemTreeKill('darwin', 75, {
      effects,
      list: () => {
        throw new Error('ps: command not found');
      },
    }).kill(100);
    await expect(listFails).rejects.toThrow(/could not list descendants of pid 100.*ps: command not found/);
    // The root is still signalled; the failure is reported, not hidden.
    expect(log).toEqual(['SIGTERM 100', 'wait 75', 'SIGKILL 100']);
  });
});

describe('tree-kill failures are surfaced, never swallowed', () => {
  const noSleep = async (): Promise<void> => {};

  it('reports a taskkill that exits non-zero, with its stderr', async () => {
    const kill = systemTreeKill('win32', 50, {
      effects: {
        exec: () => ({ status: 1, stderr: 'ERROR: Access is denied.\r\n' }),
        signal: () => 'sent',
        sleep: noSleep,
      },
    }).kill(4242);
    await expect(kill).rejects.toBeInstanceOf(TreeKillError);
    await expect(kill).rejects.toThrow('taskkill /PID 4242 /T /F exited with status 1: ERROR: Access is denied.');
  });

  it('reports a taskkill that could not be spawned', async () => {
    const kill = systemTreeKill('win32', 50, {
      effects: {
        exec: () => ({ status: null, error: 'ENOENT spawnSync taskkill' }),
        signal: () => 'sent',
        sleep: noSleep,
      },
    }).kill(4242);
    await expect(kill).rejects.toThrow('taskkill /PID 4242 /T /F could not run: ENOENT spawnSync taskkill');
  });

  it('reports an exec effect that throws instead of returning', async () => {
    const failures = await executeKillPlan(windowsKillPlan(7), {
      exec: () => {
        throw new Error('boom');
      },
      signal: () => 'sent',
      sleep: noSleep,
    });
    expect(failures).toEqual(['taskkill /PID 7 /T /F could not run: boom']);
  });

  it('treats a gone process as fine, keeps signalling the rest after a failure, and reports it', async () => {
    const log: string[] = [];
    const kill = systemTreeKill('linux', 10, {
      effects: {
        exec: () => ({ status: 0 }),
        signal: (pid, signal) => {
          log.push(`${signal} ${pid}`);
          if (pid === 101) {
            const err = new Error(`kill EPERM`) as NodeJS.ErrnoException;
            err.code = 'EPERM';
            throw err;
          }
          return pid === 102 ? 'gone' : 'sent';
        },
        sleep: async (ms) => void log.push(`wait ${ms}`),
      },
      list: () => ['100 1', '101 100', '102 101', '103 100'].join('\n'),
    }).kill(100);
    const err = await kill.catch((e: unknown) => e);
    expect(err).toBeInstanceOf(TreeKillError);
    expect((err as TreeKillError).failures).toEqual([
      'SIGTERM to pid 101 failed: kill EPERM',
      'SIGKILL to pid 101 failed: kill EPERM',
    ]);
    // Every other process in the tree was still signalled, both times.
    expect(log).toEqual([
      'SIGTERM 102',
      'SIGTERM 103',
      'SIGTERM 101',
      'SIGTERM 100',
      'wait 10',
      'SIGKILL 102',
      'SIGKILL 103',
      'SIGKILL 101',
      'SIGKILL 100',
    ]);
  });

  it('resolves when every signal was sent or found the process already gone', async () => {
    const kill = systemTreeKill('linux', 10, {
      effects: { exec: () => ({ status: 0 }), signal: (pid) => (pid === 100 ? 'gone' : 'sent'), sleep: noSleep },
      list: () => '100 1\n101 100',
    }).kill(100);
    await expect(kill).resolves.toBeUndefined();
  });
});
