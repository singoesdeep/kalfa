import { copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { renderStatus, showStatus } from '../src/cli/status.js';
import { watchRun, WATCH_EXIT } from '../src/cli/watch.js';
import { PlanSchema } from '../src/plan/schema.js';
import { ensureStateDir } from '../src/state/dir.js';
import { isRunLive } from '../src/state/lock.js';
import { readRunRecord } from '../src/state/store.js';
import { saveQueueState, type QueueState } from '../src/queue/state.js';

/**
 * W2, part 1. The interrupted tohum run was killed by hand, and `kalfa status`
 * went on printing "in progress" for a run nothing was running, with a lock
 * naming the dead pid 45632. These use that run's real state and lock.
 *
 * Every liveness check here is injected. The fixture's pid is a real number
 * that may belong to some unrelated process on the machine running the tests.
 */

const FIXTURES = fileURLToPath(new URL('./fixtures/state/', import.meta.url));
const RUN_ID = '20261201-152808';

let dir: string;
const statePath = (): string => join(dir, '.kalfa', 'state.json');
const lockPath = (): string => join(dir, '.kalfa', 'run.lock');

const plan = {
  version: 1,
  goal: 'Fix the QUIC findings',
  tasks: [
    { id: 'R1', title: 'Fix stream limits' },
    { id: 'R2', title: 'Fix idle timeout overflow' },
    { id: 'R5', title: 'Fix close reason length' },
  ],
};

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'kalfa-status-'));
  ensureStateDir(dir);
  copyFileSync(join(FIXTURES, 'interrupted-run.state.json'), statePath());
  copyFileSync(join(FIXTURES, 'stale.run.lock'), lockPath());
  writeFileSync(join(dir, 'kalfa.plan.json'), JSON.stringify(plan), 'utf8');
});

afterEach(() => {
  rmSync(dir, { recursive: true, force: true });
});

function status(isAlive: (pid: number) => boolean, json = false): { code: number; out: string } {
  let out = '';
  const code = showStatus({
    cwd: dir,
    planPath: 'kalfa.plan.json',
    json,
    isAlive,
    write: (text) => void (out += text),
  });
  return { code, out };
}

describe('status liveness on the interrupted tohum run', () => {
  it('reports the run as interrupted, lists R1 and R5, and prints the resume command', () => {
    const checked: number[] = [];
    const { code, out } = status((pid) => {
      checked.push(pid);
      return false;
    });

    expect(code).toBe(0);
    expect(checked).toEqual([45632]);
    expect(out).toContain(`run ${RUN_ID}`);
    expect(out.split('\n')[0]).toMatch(/ interrupted$/);
    expect(out).not.toContain('in progress');
    // The board agrees with the header: nothing is running any more.
    expect(out).not.toContain('running now');
    expect(out).not.toMatch(/\] R1\s+running/);
    expect(out).toMatch(/\] R1\s+interrupted/);
    expect(out).toContain('interrupted: R1, R5');
    expect(out).toContain('2 interrupted (a resume restarts them)');
    expect(out).toContain(`resume with: kalfa run --run-id ${RUN_ID}`);
    // Nothing to follow: a watcher would only report that it died.
    expect(out).not.toContain('kalfa status --watch');
  });

  it('--json carries live: false alongside the unchanged record', () => {
    const { code, out } = status(() => false, true);
    const parsed = JSON.parse(out) as Record<string, unknown>;

    expect(code).toBe(0);
    expect(parsed['live']).toBe(false);
    expect(parsed['runId']).toBe(RUN_ID);
    expect(parsed['finishedAt']).toBeUndefined();
  });

  it('leaves the state and the lock byte-for-byte as they were, and the state still loads', () => {
    const stateBefore = readFileSync(statePath());
    const lockBefore = readFileSync(lockPath());

    status(() => false);
    status(() => false, true);

    expect(readFileSync(statePath()).equals(stateBefore)).toBe(true);
    expect(readFileSync(lockPath()).equals(lockBefore)).toBe(true);

    const run = readRunRecord(dir);
    const raw = JSON.parse(stateBefore.toString('utf8')) as { schemaVersion: number };
    // The only difference is the schema's long-standing default for `replans`.
    expect(run).toEqual({ ...raw, replans: [] });
    expect(run?.schemaVersion).toBe(2);
    expect(run?.finishedAt).toBeUndefined();
    expect(run?.tasks['R1']?.status).toBe('running');
    expect(run?.tasks['R2']?.status).toBe('done');
    expect(run?.tasks['R5']?.status).toBe('running');
  });

  it('still says in progress while the lock holder is alive', () => {
    const { out } = status(() => true);
    expect(out.split('\n')[0]).toMatch(/ in progress$/);
    expect(out).toContain('2 running');
    expect(out).toContain('running now: 2');
    expect(out).toMatch(/\] R1\s+running/);
    expect(out).toContain('follow it with: kalfa status --watch');
    expect(out).not.toContain('interrupted: ');

    const json = JSON.parse(status(() => true, true).out) as Record<string, unknown>;
    expect(json['live']).toBe(true);
  });

  it('is interrupted when no lock exists at all', () => {
    rmSync(lockPath());
    let asked = false;
    const { out } = status(() => (asked = true));
    expect(asked).toBe(false);
    expect(out.split('\n')[0]).toMatch(/ interrupted$/);
  });

  it('is interrupted when a live process holds the lock for a different run', () => {
    writeFileSync(lockPath(), JSON.stringify({ pid: 777, runId: 'someone-else', startedAt: '', command: 'kalfa run' }));
    expect(isRunLive(dir, RUN_ID, { isAlive: () => true })).toBe(false);
    const { out } = status(() => true);
    expect(out.split('\n')[0]).toMatch(/ interrupted$/);
  });

  it('a finished run stays finished and is never live', () => {
    const record = JSON.parse(readFileSync(statePath(), 'utf8')) as Record<string, unknown>;
    writeFileSync(statePath(), JSON.stringify({ ...record, finishedAt: '2026-12-01T13:00:00Z' }), 'utf8');
    const { out } = status(() => true);
    expect(out.split('\n')[0]).toMatch(/ finished$/);
    expect(JSON.parse(status(() => true, true).out)['live']).toBe(false);
  });

  it('renders the same report from a record directly', () => {
    const run = readRunRecord(dir)!;
    const text = renderStatus(PlanSchema.parse(plan), run, false);
    expect(text).toContain('interrupted: R1, R5');
  });

  it('exits 1 with a message when there is no run state', () => {
    rmSync(statePath());
    const { code, out } = status(() => false);
    expect(code).toBe(1);
    expect(out).toContain('no run state found');
  });
});

describe('status --watch uses the injected pid check', () => {
  it('reports the fixture run as died when its pid is not alive', async () => {
    const checked: number[] = [];
    let out = '';
    const code = await watchRun({
      cwd: dir,
      json: false,
      tty: false,
      write: (text) => void (out += text),
      sleep: async () => undefined,
      isAlive: (pid) => {
        checked.push(pid);
        return false;
      },
    });
    expect(code).toBe(WATCH_EXIT.died);
    expect(checked).toEqual([45632]);
    expect(out).toContain(`kalfa run --run-id ${RUN_ID}`);
  });

  it('keeps watching while the injected check says the pid is alive', async () => {
    let ticks = 0;
    const code = await watchRun({
      cwd: dir,
      json: false,
      tty: false,
      write: () => undefined,
      // The run "finishes" on the second tick, so the loop has a way out.
      sleep: async () => {
        ticks += 1;
        if (ticks === 2) {
          const record = JSON.parse(readFileSync(statePath(), 'utf8')) as Record<string, unknown>;
          writeFileSync(statePath(), JSON.stringify({ ...record, finishedAt: '2026-12-01T13:00:00Z' }), 'utf8');
        }
      },
      isAlive: () => true,
    });
    expect(ticks).toBe(2);
    // R1 and R5 are still `running` in a finished record: interrupted, needs you.
    expect(code).toBe(WATCH_EXIT.needsYou);
  });
});

describe('status while a queue is unfinished (docs/QUEUE.md Q2)', () => {
  const fabricate = (overrides: Partial<QueueState> = {}): QueueState => {
    const queue: QueueState = {
      version: 1, queueId: '20261207-120000', startedAt: '2026-12-07T12:00:00.000Z',
      baseSha: 'a'.repeat(40), baseBranch: 'main', costUsd: 1.25,
      goals: [
        { id: 'G1', goal: 'first', status: 'done', startedAt: '2026-12-07T12:00:01.000Z', chainId: '20261207-120001' },
        { id: 'G2', goal: 'second', status: 'running', startedAt: '2026-12-07T12:10:00.000Z' },
        { id: 'G3', goal: 'third', status: 'pending' },
      ],
      current: { goalId: 'G2', phase: 'running', chainId: '20261207-121000' },
      ...overrides,
    };
    saveQueueState(dir, queue);
    return queue;
  };

  it('prints the queue line and adds a queue object to --json', () => {
    fabricate({ lastStop: { reason: 'interrupted', detail: 'killed' } });
    const text = status(() => false);
    expect(text.code).toBe(0);
    expect(text.out).toContain(`run ${RUN_ID}`);
    expect(text.out).toContain('queue 20261207-120000 · goal G2 (2 of 3) · running');

    const json = status(() => false, true);
    expect(json.code).toBe(0);
    const parsed = JSON.parse(json.out) as Record<string, unknown>;
    expect(parsed['runId']).toBe(RUN_ID);
    expect(parsed['queue']).toEqual({
      queueId: '20261207-120000', goalId: 'G2', position: 2, total: 3, phase: 'running', costUsd: 1.25,
      lastStop: { reason: 'interrupted', detail: 'killed' },
    });
  });

  it('shows the next pending goal between goals', () => {
    fabricate({ current: undefined });
    expect(status(() => false).out).toContain('queue 20261207-120000 · goal G3 (3 of 3) · pending');
  });

  it('shows the unfinished queue even when a newer queue has ended', () => {
    // The queue `kalfa auto --queue --resume` would continue: the newest without an endReason.
    fabricate();
    saveQueueState(dir, {
      version: 1, queueId: '20261207-130000', startedAt: '2026-12-07T13:00:00.000Z',
      baseSha: 'a'.repeat(40), baseBranch: 'main', costUsd: 0,
      goals: [{ id: 'G1', goal: 'other', status: 'done' }],
      endReason: 'no_pending', finishedAt: '2026-12-07T13:05:00.000Z',
    });
    expect(status(() => false).out).toContain('queue 20261207-120000 · goal G2 (2 of 3) · running');
    const parsed = JSON.parse(status(() => false, true).out) as Record<string, unknown>;
    expect(parsed['queue']).toMatchObject({ queueId: '20261207-120000', goalId: 'G2', position: 2, total: 3, phase: 'running' });
  });

  it('leaves text and --json unchanged once the queue has ended', () => {
    const before = { text: status(() => false).out, json: status(() => false, true).out };
    fabricate({ current: undefined, endReason: 'no_pending', finishedAt: '2026-12-07T13:00:00.000Z' });
    const text = status(() => false).out;
    const json = status(() => false, true).out;
    expect(text).toBe(before.text);
    expect(text).not.toContain('queue ');
    expect(json).toBe(before.json);
    expect(JSON.parse(json)).not.toHaveProperty('queue');
  });
});
