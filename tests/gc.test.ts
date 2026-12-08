import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { parse as parseYaml } from 'yaml';
import { runGc } from '../src/cli/gc.js';
import { loadConfig } from '../src/config/load.js';
import { ConfigSchema, IsolationSchema } from '../src/config/schema.js';
import { NOT_QUEUE_OWNED, OUTSIDE_ROOTS, THROUGH_LINK, UNCOMMITTED, applyGc, collectGarbage, planGc, type GcPlan } from '../src/gc/gc.js';
import { MalformedLockError } from '../src/state/lock.js';
import { STATE_SCHEMA_VERSION } from '../src/state/schema.js';

/**
 * `kalfa gc` against real git worktrees in a temp directory: the repository
 * is `<base>/my repo`, the worktree root `<base>/wt` (isolation.dir `../wt`).
 * Run ids have the autopilot's shape so chain files can name them.
 */

let base: string;
let repo: string;
let wtRoot: string;
const config = { isolation: { dir: '../wt' } };
const NOW = new Date('2026-12-01T12:00:00Z');
const dead = (): boolean => false;

const gitIn = (cwd: string, args: string[]): string =>
  execFileSync('git', args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] }).trim();
/** Branch names only: `git branch --list` marks a branch checked out in a worktree with `+`, which removal changes. */
const branches = (): string => gitIn(repo, ['branch', '--list', '--format=%(refname:short)']);

beforeEach(() => {
  base = mkdtempSync(join(tmpdir(), 'kalfa gc '));
  repo = join(base, 'my repo');
  wtRoot = join(base, 'wt');
  execFileSync('git', ['init', '-q', repo]);
  gitIn(repo, ['config', 'user.email', 'test@example.com']);
  gitIn(repo, ['config', 'user.name', 'Test']);
  gitIn(repo, ['config', 'commit.gpgsign', 'false']);
  gitIn(repo, ['config', 'core.autocrlf', 'false']);
  writeFileSync(join(repo, 'seed.txt'), 'seed\n', 'utf8');
  writeFileSync(join(repo, '.gitignore'), '.kalfa/\n', 'utf8');
  gitIn(repo, ['add', '.']);
  gitIn(repo, ['commit', '-q', '-m', 'seed']);
  mkdirSync(wtRoot, { recursive: true });
});

afterEach(() => {
  rmSync(base, { recursive: true, force: true, maxRetries: 3 });
});

interface RunOpts {
  /** ISO time, or undefined for an unfinished run. */
  finishedAt?: string;
  tasks?: string[];
  artifacts?: boolean;
  current?: boolean;
  /** Fabricate no worktree on disk. */
  noWorktree?: boolean;
}

/** A run with a real worktree on `kalfa/<id>`, task worktrees, and its state file. */
function makeRun(id: string, opts: RunOpts = {}): string {
  const worktree = join(wtRoot, id);
  if (!opts.noWorktree) {
    gitIn(repo, ['worktree', 'add', '-q', '-b', `kalfa/${id}`, worktree, 'HEAD']);
    for (const task of opts.tasks ?? []) {
      gitIn(repo, ['worktree', 'add', '-q', '-b', `kalfa/${id}--${task}`, join(`${worktree}.tasks`, task), 'HEAD']);
    }
  }
  const record = {
    schemaVersion: STATE_SCHEMA_VERSION,
    runId: id,
    startedAt: '2026-11-01T00:00:00Z',
    ...(opts.finishedAt ? { finishedAt: opts.finishedAt } : {}),
    planPath: 'kalfa.plan.json',
    branch: `kalfa/${id}`,
    isolation: 'worktree',
    worktree,
    tasks: {},
  };
  const runDir = join(repo, '.kalfa', 'runs', id);
  mkdirSync(runDir, { recursive: true });
  writeFileSync(join(runDir, 'state.json'), JSON.stringify(record), 'utf8');
  if (opts.current) writeFileSync(join(repo, '.kalfa', 'state.json'), JSON.stringify(record), 'utf8');
  if (opts.artifacts) {
    mkdirSync(join(runDir, 'artifacts', 'T1', '1'), { recursive: true });
    writeFileSync(join(runDir, 'artifacts', 'T1', '1', 'stdout.txt'), 'x'.repeat(500), 'utf8');
  }
  return worktree;
}

const candidateIds = (plan: GcPlan): string[] => plan.candidates.map((c) => c.runId).sort();
const day = (n: number): string => new Date(NOW.getTime() - n * 24 * 60 * 60 * 1000).toISOString();

describe('kalfa gc', () => {
  it('a dry run deletes nothing and reports the candidates and the space they would free', () => {
    const paths = [1, 2, 3, 4, 5].map((n) => makeRun(`20261101-00000${n}`, { finishedAt: day(10 - n), tasks: ['T1'] }));
    const before = branches();
    const plan = planGc(repo, config, { now: NOW, isAlive: dead });
    expect(candidateIds(plan)).toEqual(['20261101-000001', '20261101-000002']);
    expect(plan.candidates[0]!.paths.map((p) => p.kind).sort()).toEqual(['task-worktree', 'worktree']);
    expect(plan.candidates.every((c) => c.paths.every((p) => p.bytes > 0 && !p.skip))).toBe(true);

    for (const p of paths) {
      expect(existsSync(p)).toBe(true);
      expect(existsSync(`${p}.tasks`)).toBe(true);
    }
    expect(branches()).toBe(before);
  });

  it('the CLI lists each candidate run with the space it would free', () => {
    // The default worktree root, as `kalfa gc` uses it without a kalfa.yaml.
    wtRoot = join(base, '.kalfa-worktrees', 'my repo');
    mkdirSync(wtRoot, { recursive: true });
    for (const n of [1, 2, 3, 4]) makeRun(`20261101-00000${n}`, { finishedAt: day(10 - n) });
    const out: string[] = [];
    runGc(repo, {}, (t) => out.push(t), { now: NOW, isAlive: dead });
    const text = out.join('');
    expect(text).toMatch(/^run 20261101-000001 \(finished [^)]+\): would free \d+(\.\d)? (B|KB|MB)$/m);
    expect(text).not.toContain('run 20261101-000002');
    expect(text).toMatch(/^in all: would free /m);
    expect(text.trimEnd().endsWith('nothing deleted; pass --yes to remove')).toBe(true);
    expect(existsSync(join(wtRoot, '20261101-000001'))).toBe(true);

    const json: string[] = [];
    runGc(repo, { json: true }, (t) => json.push(t), { now: NOW, isAlive: dead });
    expect((JSON.parse(json.join('')) as GcPlan).candidates.map((c) => c.runId)).toEqual(['20261101-000001']);
    expect(existsSync(join(wtRoot, '20261101-000001'))).toBe(true);

    const removed: string[] = [];
    runGc(repo, { yes: true, keep: '2' }, (t) => removed.push(t), { now: NOW, isAlive: dead });
    expect(removed.join('')).toMatch(/20261101-000002 {2}worktree {2}.+ {2}removed/);
    expect(existsSync(join(wtRoot, '20261101-000001'))).toBe(false);
    expect(existsSync(join(wtRoot, '20261101-000002'))).toBe(false);
    expect(existsSync(join(wtRoot, '20261101-000003'))).toBe(true);
  });

  it('--keep keeps the newest n finished runs and --older-than limits removal to runs finished before then', () => {
    makeRun('20261101-000001', { finishedAt: day(30) });
    makeRun('20261101-000002', { finishedAt: day(20) });
    makeRun('20261101-000003', { finishedAt: day(5) });
    makeRun('20261101-000004', { finishedAt: day(2) });
    makeRun('20261101-000005', { finishedAt: day(1) });
    makeRun('20261101-000006'); // unfinished

    expect(candidateIds(planGc(repo, config, { now: NOW, isAlive: dead }))).toEqual(['20261101-000001', '20261101-000002']);
    expect(candidateIds(planGc(repo, config, { keep: 1, now: NOW, isAlive: dead }))).toEqual([
      '20261101-000001', '20261101-000002', '20261101-000003', '20261101-000004',
    ]);
    expect(candidateIds(planGc(repo, config, { keep: 0, now: NOW, isAlive: dead }))).toEqual([
      '20261101-000001', '20261101-000002', '20261101-000003', '20261101-000004', '20261101-000005',
    ]);
    expect(candidateIds(planGc(repo, config, { keep: 0, olderThanDays: 10, now: NOW, isAlive: dead }))).toEqual([
      '20261101-000001', '20261101-000002',
    ]);
    expect(candidateIds(planGc(repo, config, { keep: 0, olderThanDays: 25, now: NOW, isAlive: dead }))).toEqual([
      '20261101-000001',
    ]);
    const plan = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    expect(plan.kept).toContainEqual({ runId: '20261101-000006', why: 'not finished' });
  });

  it('never touches the current run, a live-locked run, a run in an unfinished chain, or a protected run', () => {
    const current = makeRun('20261101-000001', { finishedAt: day(9), current: true, tasks: ['T1'] });
    const locked = makeRun('20261101-000002', { finishedAt: day(8), tasks: ['T1'] });
    const chained = makeRun('20261101-000003', { finishedAt: day(7), tasks: ['T1'] });
    const chainedRoot = makeRun('20261101-000004', { finishedAt: day(6) });
    const protectedRun = makeRun('20261101-000005', { finishedAt: day(5) });
    const endedChain = makeRun('20261101-000006', { finishedAt: day(4) });
    const free = makeRun('20261101-000007', { finishedAt: day(3) });

    writeFileSync(
      join(repo, '.kalfa', 'run.lock'),
      JSON.stringify({ pid: 424242, runId: '20261101-000002', startedAt: day(8), command: 'kalfa run' }),
      'utf8',
    );
    const chain = (id: string, runs: string[], endReason?: string): void => {
      mkdirSync(join(repo, '.kalfa', 'auto'), { recursive: true });
      writeFileSync(
        join(repo, '.kalfa', 'auto', `${id}.json`),
        JSON.stringify({ chainId: id, startedAt: day(9), runs: runs.map((runId) => ({ runId })), ...(endReason ? { endReason } : {}) }),
        'utf8',
      );
    };
    chain('20261101-000004', ['20261101-000004', '20261101-000003']);
    chain('20261101-000006', ['20261101-000006'], 'converged');

    const before = branches();
    const plan = planGc(repo, config, {
      keep: 0,
      now: NOW,
      isAlive: (pid) => pid === 424242,
      protectedRunIds: new Set(['20261101-000005']),
    });
    expect(candidateIds(plan)).toEqual(['20261101-000006', '20261101-000007']);
    const why = Object.fromEntries(plan.kept.map((k) => [k.runId, k.why]));
    expect(why['20261101-000001']).toBe('current run');
    expect(why['20261101-000002']).toBe('held by a live lock');
    expect(why['20261101-000003']).toBe('in unfinished chain 20261101-000004');
    expect(why['20261101-000004']).toBe('in unfinished chain 20261101-000004');
    expect(why['20261101-000005']).toBe('protected');

    const results = applyGc(plan);
    expect(results.every((r) => r.result === 'removed')).toBe(true);
    for (const p of [current, locked, chained, chainedRoot, protectedRun]) expect(existsSync(p)).toBe(true);
    for (const p of [current, locked, chained]) expect(existsSync(join(`${p}.tasks`, 'T1'))).toBe(true);
    expect(existsSync(endedChain)).toBe(false);
    expect(existsSync(free)).toBe(false);

    // A lock whose process is dead protects nothing.
    const stale = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    expect(candidateIds(stale)).toContain('20261101-000002');
    expect(branches()).toBe(before);
  });

  it('skips and lists a dirty run worktree, and removes a dirty task worktree of a finished run', () => {
    const run = makeRun('20261101-000001', { finishedAt: day(9), tasks: ['T1'] });
    const task = join(`${run}.tasks`, 'T1');
    writeFileSync(join(run, 'wip.txt'), 'unsaved\n', 'utf8');
    writeFileSync(join(task, 'seed.txt'), 'changed\n', 'utf8');
    writeFileSync(join(task, 'scratch.txt'), 'scratch\n', 'utf8');
    const before = branches();

    const plan = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    const paths = plan.candidates[0]!.paths;
    expect(paths.find((p) => p.kind === 'worktree')!.skip).toBe(UNCOMMITTED);
    expect(paths.find((p) => p.kind === 'task-worktree')!.skip).toBeUndefined();

    const results = applyGc(plan);
    expect(results.find((r) => r.kind === 'worktree')!.result).toBe(`skipped: ${UNCOMMITTED}`);
    expect(results.find((r) => r.kind === 'task-worktree')!.result).toBe('removed');
    expect(existsSync(join(run, 'wip.txt'))).toBe(true);
    expect(existsSync(task)).toBe(false);
    expect(existsSync(`${run}.tasks`)).toBe(false);
    expect(gitIn(repo, ['worktree', 'list', '--porcelain'])).not.toContain('.tasks/T1');
    expect(branches()).toBe(before);
    expect(branches()).toContain(`kalfa/20261101-000001--T1`);
  });

  it('--artifacts removes the artifacts directory and keeps state.json', () => {
    makeRun('20261101-000001', { finishedAt: day(9), artifacts: true });
    const runDir = join(repo, '.kalfa', 'runs', '20261101-000001');

    const without = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    expect(without.candidates[0]!.paths.some((p) => p.kind === 'artifacts')).toBe(false);
    applyGc(without);
    expect(existsSync(join(runDir, 'artifacts'))).toBe(true);

    const plan = planGc(repo, config, { keep: 0, artifacts: true, now: NOW, isAlive: dead });
    const artifacts = plan.candidates[0]!.paths.find((p) => p.kind === 'artifacts')!;
    expect(artifacts.bytes).toBeGreaterThanOrEqual(500);
    const results = applyGc(plan);
    expect(results.find((r) => r.kind === 'artifacts')!.result).toBe('removed');
    expect(existsSync(join(runDir, 'artifacts'))).toBe(false);
    expect(JSON.parse(readFileSync(join(runDir, 'state.json'), 'utf8')).runId).toBe('20261101-000001');
  });

  it('refuses a path that resolves outside the worktree root and state directory, and leaves its target untouched', () => {
    const outside = join(base, 'precious');
    mkdirSync(outside, { recursive: true });
    writeFileSync(join(outside, 'keep.txt'), 'keep me\n', 'utf8');
    makeRun('20261101-000001', { finishedAt: day(9), noWorktree: true });
    const link = join(wtRoot, '20261101-000001');
    symlinkSync(outside, link, 'junction');
    const before = branches();

    const plan = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    const entry = plan.candidates[0]!.paths.find((p) => p.kind === 'worktree')!;
    expect(entry.skip).toBe(OUTSIDE_ROOTS);
    expect(entry.bytes).toBe(0);

    const results = applyGc(plan);
    expect(results).toEqual([
      { runId: '20261101-000001', kind: 'worktree', path: entry.path, result: `skipped: ${OUTSIDE_ROOTS}` },
    ]);
    expect(readFileSync(join(outside, 'keep.txt'), 'utf8')).toBe('keep me\n');
    expect(existsSync(link)).toBe(true);
    expect(branches()).toBe(before);
  });

  it('re-checks containment at removal: a path swapped for a link after planning is refused', () => {
    const outside = join(base, 'precious');
    mkdirSync(outside, { recursive: true });
    writeFileSync(join(outside, 'keep.txt'), 'keep me\n', 'utf8');
    makeRun('20261101-000001', { finishedAt: day(9), noWorktree: true });
    const dir = join(wtRoot, '20261101-000001');
    mkdirSync(dir);
    const plan = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    expect(plan.candidates[0]!.paths[0]!.skip).toBeUndefined();

    rmSync(dir, { recursive: true });
    symlinkSync(outside, dir, 'junction');
    expect(applyGc(plan)[0]!.result).toBe(`skipped: ${OUTSIDE_ROOTS}`);
    expect(readFileSync(join(outside, 'keep.txt'), 'utf8')).toBe('keep me\n');
  });

  it("refuses a link under the root that leads to another run's worktree, and leaves that worktree registered", () => {
    const kept = makeRun('20261101-000002', { finishedAt: day(8) });
    makeRun('20261101-000001', { finishedAt: day(9), noWorktree: true });
    const link = join(wtRoot, '20261101-000001');
    symlinkSync(kept, link, 'junction');
    const before = branches();

    const plan = planGc(repo, config, {
      keep: 0,
      now: NOW,
      isAlive: dead,
      protectedRunIds: new Set(['20261101-000002']),
    });
    expect(candidateIds(plan)).toEqual(['20261101-000001']);
    const entry = plan.candidates[0]!.paths.find((p) => p.kind === 'worktree')!;
    expect(entry.skip).toBe(THROUGH_LINK);
    expect(entry.bytes).toBe(0);

    expect(applyGc(plan)).toEqual([
      { runId: '20261101-000001', kind: 'worktree', path: entry.path, result: `skipped: ${THROUGH_LINK}` },
    ]);
    expect(existsSync(join(kept, 'seed.txt'))).toBe(true);
    expect(gitIn(repo, ['worktree', 'list', '--porcelain'])).toContain('20261101-000002');
    expect(branches()).toBe(before);
  });

  it('re-checks for links at removal: a run worktree swapped for a link to a kept worktree after planning is refused', () => {
    const kept = makeRun('20261101-000002', { finishedAt: day(8) });
    makeRun('20261101-000001', { finishedAt: day(9), noWorktree: true });
    const dir = join(wtRoot, '20261101-000001');
    mkdirSync(dir);
    const plan = planGc(repo, config, {
      keep: 0,
      now: NOW,
      isAlive: dead,
      protectedRunIds: new Set(['20261101-000002']),
    });
    expect(plan.candidates[0]!.paths[0]!.skip).toBeUndefined();

    rmSync(dir, { recursive: true });
    symlinkSync(kept, dir, 'junction');
    expect(applyGc(plan)[0]!.result).toBe(`skipped: ${THROUGH_LINK}`);
    expect(existsSync(join(kept, 'seed.txt'))).toBe(true);
    expect(gitIn(repo, ['worktree', 'list', '--porcelain'])).toContain('20261101-000002');
  });

  it('fails closed on a malformed run lock: nothing is planned or removed', () => {
    const run = makeRun('20261101-000001', { finishedAt: day(9) });
    writeFileSync(join(repo, '.kalfa', 'run.lock'), '{"pid": 4242', 'utf8');

    expect(() => planGc(repo, config, { keep: 0, now: NOW, isAlive: () => true })).toThrow(MalformedLockError);
    expect(() => collectGarbage(repo, config, { keep: 0, now: NOW, isAlive: () => true })).toThrow(MalformedLockError);
    expect(existsSync(run)).toBe(true);
  });

  it('removes a leftover directory under the root that git does not list as a worktree, and keeps every branch', () => {
    makeRun('20261101-000001', { finishedAt: day(9), noWorktree: true });
    const dir = join(wtRoot, '20261101-000001');
    mkdirSync(join(dir, 'node_modules', 'x'), { recursive: true });
    writeFileSync(join(dir, 'node_modules', 'x', 'index.js'), 'module.exports = 1;\n', 'utf8');
    const before = branches();
    const results = applyGc(planGc(repo, config, { keep: 0, now: NOW, isAlive: dead }));
    expect(results.map((r) => r.result)).toEqual(['removed']);
    expect(existsSync(dir)).toBe(false);
    expect(branches()).toBe(before);
  });
});

describe('kalfa gc and queues', () => {
  const QUEUE = '20261101-120000';
  /** A finished chain file naming its runs, as `.kalfa/auto/<chainId>.json`. */
  const endedChain = (id: string, runs: string[]): void => {
    mkdirSync(join(repo, '.kalfa', 'auto'), { recursive: true });
    writeFileSync(
      join(repo, '.kalfa', 'auto', `${id}.json`),
      JSON.stringify({ chainId: id, startedAt: day(9), runs: runs.map((runId) => ({ runId })), endReason: 'converged' }),
      'utf8',
    );
  };
  /** `.kalfa/queue/<QUEUE>.json`: G1 and G2 done on their chains, G3 still pending; ended when `ended`. */
  const queueState = (ended: boolean): void => {
    mkdirSync(join(repo, '.kalfa', 'queue'), { recursive: true });
    const state = {
      version: 1, queueId: QUEUE, startedAt: day(9), baseSha: gitIn(repo, ['rev-parse', 'HEAD']), baseBranch: 'main',
      initialPlan: { chainId: '20261101-000001', endReason: 'converged', costUsd: 0 },
      goals: [
        { id: 'G1', goal: 'one', status: 'done', chainId: '20261101-000002', endReason: 'converged' },
        { id: 'G2', goal: 'two', status: 'done', chainId: '20261101-000004', endReason: 'converged' },
        { id: 'G3', goal: 'three', status: ended ? 'skipped' : 'pending' },
        { id: 'G4', goal: 'four', status: ended ? 'skipped' : 'pending' },
      ],
      costUsd: 0,
      ...(ended ? { endReason: 'no_pending', finishedAt: day(4) } : {}),
    };
    writeFileSync(join(repo, '.kalfa', 'queue', `${QUEUE}.json`), JSON.stringify(state), 'utf8');
  };

  it("never lists the runs of an unfinished queue's goal chains, and lists them once the queue has ended", () => {
    const runs = ['20261101-000001', '20261101-000002', '20261101-000003', '20261101-000004'];
    const paths = runs.map((id, i) => makeRun(id, { finishedAt: day(9 - i), tasks: ['T1'] }));
    const outsider = makeRun('20261101-000009', { finishedAt: day(3) });
    endedChain('20261101-000001', ['20261101-000001']);
    endedChain('20261101-000002', ['20261101-000002', '20261101-000003']);
    endedChain('20261101-000004', ['20261101-000004']);
    queueState(false);

    const plan = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    expect(candidateIds(plan)).toEqual(['20261101-000009']);
    const why = Object.fromEntries(plan.kept.map((k) => [k.runId, k.why]));
    for (const id of runs) expect(why[id]).toBe(`in unfinished queue ${QUEUE}`);
    applyGc(plan);
    for (const p of paths) {
      expect(existsSync(p)).toBe(true);
      expect(existsSync(join(`${p}.tasks`, 'T1'))).toBe(true);
    }
    expect(existsSync(outsider)).toBe(false);

    queueState(true);
    const ended = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    // The outsider's state.json stays, so it is listed again, with nothing left on disk.
    expect(candidateIds(ended)).toEqual([...runs, '20261101-000009']);
    expect(applyGc(ended).every((r) => r.result === 'removed')).toBe(true);
    for (const p of paths) expect(existsSync(p)).toBe(false);
  });

  it("keeps an unfinished queue's planning worktrees, and lists them with no run once it has ended", () => {
    const plan1 = join(wtRoot, `${QUEUE}-G1-plan`);
    gitIn(repo, ['worktree', 'add', '-q', '--detach', plan1, 'HEAD']);
    // The owner token the queue writes into the admin dir (ADR 0132).
    writeFileSync(join(gitIn(plan1, ['rev-parse', '--absolute-git-dir']), 'kalfa-queue-owner'), `${QUEUE}-0f6c\n`, 'utf8');
    // A clean user worktree and a plain directory at planning paths carry no token: never removed.
    const userTree = join(wtRoot, `${QUEUE}-G3-plan`);
    gitIn(repo, ['worktree', 'add', '-q', '--detach', userTree, 'HEAD']);
    const plainDir = join(wtRoot, `${QUEUE}-G4-plan`);
    mkdirSync(plainDir);
    writeFileSync(join(plainDir, 'mine.txt'), 'mine\n', 'utf8');
    // A planning path that leads outside the roots is refused, as for any run path.
    const elsewhere = join(base, 'elsewhere');
    mkdirSync(elsewhere);
    writeFileSync(join(elsewhere, 'keep.txt'), 'keep\n', 'utf8');
    const plan2 = join(wtRoot, `${QUEUE}-G2-plan`);
    symlinkSync(elsewhere, plan2, 'junction');
    queueState(false);

    const open = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    expect(open.candidates).toEqual([]);
    applyGc(open);
    expect(existsSync(plan1)).toBe(true);

    queueState(true);
    const ended = planGc(repo, config, { keep: 0, now: NOW, isAlive: dead });
    expect(ended.candidates).toHaveLength(1);
    const candidate = ended.candidates[0]!;
    expect(candidate.runId).toBeUndefined();
    expect(candidate.queueId).toBe(QUEUE);
    expect(candidate.paths.map((p) => [p.kind, p.path, p.skip])).toEqual([
      ['worktree', plan1, undefined],
      ['worktree', plan2, OUTSIDE_ROOTS],
      ['worktree', userTree, NOT_QUEUE_OWNED],
      ['worktree', plainDir, NOT_QUEUE_OWNED],
    ]);
    const results = applyGc(ended);
    expect(results.map((r) => [r.queueId, r.runId, r.result])).toEqual([
      [QUEUE, undefined, 'removed'],
      [QUEUE, undefined, `skipped: ${OUTSIDE_ROOTS}`],
      [QUEUE, undefined, `skipped: ${NOT_QUEUE_OWNED}`],
      [QUEUE, undefined, `skipped: ${NOT_QUEUE_OWNED}`],
    ]);
    expect(existsSync(plan1)).toBe(false);
    expect(existsSync(userTree)).toBe(true);
    expect(readFileSync(join(plainDir, 'mine.txt'), 'utf8')).toBe('mine\n');
    expect(readFileSync(join(elsewhere, 'keep.txt'), 'utf8')).toBe('keep\n');
    expect(gitIn(repo, ['worktree', 'list'])).not.toContain('-G1-plan');
  });
});

describe('isolation.gc', () => {
  const minimal = 'agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n';

  it('is optional: the repository kalfa.yaml and a config without it load, and absent means no auto collection', () => {
    const own = loadConfig(process.cwd()).config;
    expect(own.isolation.gc?.auto ?? false).toBe(false);

    writeFileSync(join(repo, 'kalfa.yaml'), minimal, 'utf8');
    const { config: loaded } = loadConfig(repo);
    expect(loaded.isolation.gc).toBeUndefined();
    expect(loaded.isolation.gc?.auto ?? false).toBe(false);
    expect(loaded).toEqual(ConfigSchema.parse(parseYaml(minimal)));

    expect(IsolationSchema.parse({ gc: {} }).gc).toEqual({ auto: false });
    expect(IsolationSchema.parse({ gc: { keep: 0, older_than_days: 1.5, artifacts: true, auto: true } }).gc)
      .toEqual({ keep: 0, older_than_days: 1.5, artifacts: true, auto: true });
    expect(() => IsolationSchema.parse({ gc: { keep: 1.5 } })).toThrow();
    expect(() => IsolationSchema.parse({ gc: { keep: -1 } })).toThrow();
    expect(() => IsolationSchema.parse({ gc: { older_than_days: -1 } })).toThrow();
    expect(() => IsolationSchema.parse({ gc: { kep: 1 } })).toThrow();
  });

  it('supplies the defaults of kalfa gc, and command-line flags win over it', () => {
    makeRun('20261101-000001', { finishedAt: day(30), artifacts: true });
    makeRun('20261101-000002', { finishedAt: day(20), artifacts: true });
    makeRun('20261101-000003', { finishedAt: day(5), artifacts: true });
    makeRun('20261101-000004', { finishedAt: day(1), artifacts: true });
    writeFileSync(
      join(repo, 'kalfa.yaml'),
      `${minimal}isolation:\n  dir: ../wt\n  gc:\n    keep: 1\n    older_than_days: 10\n    artifacts: true\n`,
      'utf8',
    );
    const plan = (opts: Parameters<typeof runGc>[1]): GcPlan => {
      const out: string[] = [];
      runGc(repo, { ...opts, json: true }, (t) => out.push(t), { now: NOW, isAlive: dead });
      return JSON.parse(out.join('')) as GcPlan;
    };
    const kinds = (p: GcPlan): string[] => [...new Set(p.candidates.flatMap((c) => c.paths.map((x) => x.kind)))].sort();

    // From the config: keep 1, older than 10 days, with artifacts.
    const fromConfig = plan({});
    expect(candidateIds(fromConfig)).toEqual(['20261101-000001', '20261101-000002']);
    expect(kinds(fromConfig)).toEqual(['artifacts', 'worktree']);

    // Each flag overrides its key.
    expect(candidateIds(plan({ keep: '3' }))).toEqual(['20261101-000001']);
    expect(candidateIds(plan({ olderThan: '25' }))).toEqual(['20261101-000001']);
    expect(candidateIds(plan({ olderThan: '0' }))).toEqual(['20261101-000001', '20261101-000002', '20261101-000003']);
    expect(kinds(plan({ artifacts: false }))).toEqual(['worktree']);

    // Without isolation.gc the built-in defaults hold: keep 3, no age limit, no artifacts.
    writeFileSync(join(repo, 'kalfa.yaml'), `${minimal}isolation:\n  dir: ../wt\n`, 'utf8');
    const builtIn = plan({});
    expect(candidateIds(builtIn)).toEqual(['20261101-000001']);
    expect(kinds(builtIn)).toEqual(['worktree']);
  });
});
