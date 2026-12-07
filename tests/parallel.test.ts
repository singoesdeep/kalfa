import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ConfigSchema } from '../src/config/schema.js';
import { PlanSchema } from '../src/plan/schema.js';
import { Runner, type RunnerEvent } from '../src/runner/runner.js';
import { prepareWorktree, type Workspace } from '../src/runner/workspace.js';
import { Mutex, formatWaves, runShare, newLaneHost, tasksRootFor, waves } from '../src/runner/lanes.js';
import { validateRevision, replanPrompt, type ReplanInput } from '../src/plan/replan.js';
import { StateStore } from '../src/state/store.js';
import { ArtifactStore } from '../src/state/artifacts.js';
import { Journal } from '../src/journal/journal.js';
import { readAdrs } from '../src/adr/adr.js';
import { createRenderer } from '../src/cli/render.js';
import { renderBoardPlain } from '../src/board/board.js';
import { WATCH_EXIT, watchRun } from '../src/cli/watch.js';
import { runDoctor } from '../src/doctor/doctor.js';
import type { RunRecord } from '../src/types.js';
import type { AgentInvoker } from '../src/agents/provider.js';
import type { AgentRun } from '../src/types.js';

/**
 * Parallel lanes, against real git, with every agent stubbed.
 *
 * The stubs are async and wait on each other, so the concurrency here is real:
 * a test that says two tasks overlapped proves it with a barrier both had to
 * reach, not with timestamps that a fast machine could line up by accident.
 */

// Several worktrees, setups and landings per test: real git is slow on Windows.
vi.setConfig({ testTimeout: 60_000 });

let base: string;
let repo: string;

const gitIn = (cwd: string, args: string[]): string =>
  execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
const git = (args: string[]): string => gitIn(repo, args);

beforeEach(() => {
  base = mkdtempSync(join(tmpdir(), 'kalfa par '));
  repo = join(base, 'repo');
  execFileSync('git', ['init', '-q', repo]);
  git(['config', 'user.email', 'test@example.com']);
  git(['config', 'user.name', 'Test']);
  git(['config', 'commit.gpgsign', 'false']);
  git(['config', 'core.autocrlf', 'false']);
  writeFileSync(join(repo, 'seed.txt'), 'seed\n', 'utf8');
  git(['add', '.']);
  git(['commit', '-q', '-m', 'seed']);
});

afterEach(() => {
  rmSync(base, { recursive: true, force: true });
});

const ok = (cost = 0.01): AgentRun => ({ text: 'done', ok: true, costUsd: cost, costKnown: true, durationMs: 5 });
const sleep = (ms: number): Promise<void> => new Promise((r) => setTimeout(r, ms));

/** Resolves when `n` parties have arrived, or false after a timeout — never hangs a test. */
function barrier(n: number, timeoutMs = 8000) {
  let arrived = 0;
  let release!: () => void;
  const all = new Promise<void>((r) => (release = r));
  return {
    async arrive(): Promise<boolean> {
      arrived += 1;
      if (arrived >= n) release();
      return Promise.race([all.then(() => true), sleep(timeoutMs).then(() => false)]);
    },
  };
}

/** A promise with its resolver outside, for "wait until T1 has landed". */
function signal() {
  let fire!: () => void;
  const fired = new Promise<void>((r) => (fire = r));
  return { fire, fired };
}

interface Call {
  taskId: string;
  attempt: number;
  cwd: string;
  prompt: string;
  maxBudgetUsd?: number;
}

type Step = (call: Call, opts: { cwd: string; signal?: AbortSignal }) => Promise<AgentRun> | AgentRun;

/** A builder scripted per task and attempt, writing into whatever worktree it is handed. */
function builder(script: Record<string, Step | Step[]>, calls: Call[] = []): AgentInvoker {
  const attempts = new Map<string, number>();
  return {
    label: 'stub',
    provider: 'claude',
    invoke: async (prompt: string, opts: { cwd: string; maxBudgetUsd?: number; signal?: AbortSignal }) => {
      const taskId = /# Task ([^:\s]+):/.exec(prompt)?.[1] ?? '?';
      const attempt = (attempts.get(taskId) ?? 0) + 1;
      attempts.set(taskId, attempt);
      const call: Call = {
        taskId,
        attempt,
        cwd: opts.cwd,
        prompt,
        ...(opts.maxBudgetUsd !== undefined ? { maxBudgetUsd: opts.maxBudgetUsd } : {}),
      };
      calls.push(call);
      // Let other lanes interleave even when a step does not wait on anything.
      await sleep(10);
      const entry = script[taskId];
      const step = Array.isArray(entry) ? entry[Math.min(attempt, entry.length) - 1]! : entry;
      if (!step) throw new Error(`no script for ${taskId}`);
      return step(call, opts);
    },
  } as unknown as AgentInvoker;
}

const write =
  (file: string, content = 'x\n'): Step =>
  (call) => {
    mkdirSync(join(call.cwd, file, '..'), { recursive: true });
    writeFileSync(join(call.cwd, file), content, 'utf8');
    return ok();
  };

function setup(opts: {
  tasks: Array<Record<string, unknown>>;
  builder: AgentInvoker;
  planner?: AgentInvoker;
  config?: Record<string, unknown>;
  policy?: Record<string, unknown>;
  signal?: AbortSignal;
  recordedPath?: string;
}) {
  const runId = 'run1';
  const config = ConfigSchema.parse({
    agents: { builder: { provider: 'claude' } },
    gates: [],
    ...opts.config,
    policy: { review: false, parallel: 2, max_attempts: 2, replan: false, ...opts.policy },
  });
  const ws: Workspace = prepareWorktree({
    repo,
    runId,
    policy: config.policy,
    isolation: config.isolation,
    ...(opts.recordedPath ? { recordedPath: opts.recordedPath } : {}),
  });
  const plan = PlanSchema.parse({ version: 1, goal: 'test', tasks: opts.tasks });
  if (!existsSync(join(repo, 'kalfa.plan.json'))) {
    writeFileSync(join(repo, 'kalfa.plan.json'), `${JSON.stringify(plan, null, 2)}\n`, 'utf8');
  }
  const store = new StateStore(repo, runId, 'kalfa.plan.json');
  const journal = new Journal(repo, runId);
  const artifacts = new ArtifactStore(repo, runId);
  const events: Array<RunnerEvent & { at: number }> = [];
  const listeners: Array<(e: RunnerEvent) => void> = [];
  const runner = new Runner({
    cwd: repo,
    workDir: ws.workDir,
    config,
    plan,
    planPath: 'kalfa.plan.json',
    runId,
    store,
    journal,
    artifacts,
    ...(opts.signal ? { signal: opts.signal } : {}),
    onEvent: (e) => {
      events.push({ ...e, at: Date.now() });
      for (const l of listeners) l(e);
    },
    makeInvoker: () => opts.builder,
    ...(opts.planner ? { makePlanner: () => opts.planner! } : {}),
  });
  const on = (fn: (e: RunnerEvent) => void): void => void listeners.push(fn);
  const doneSignal = (taskId: string) => {
    const s = signal();
    on((e) => {
      if (e.type === 'task_done' && e.taskId === taskId) s.fire();
    });
    return s.fired;
  };
  return { ws, runner, store, journal, events, on, doneSignal, config };
}

const subjects = (ws: Workspace): string[] => gitIn(ws.workDir, ['log', '--format=%s', 'HEAD']).split('\n');

describe('parallel: independent tasks run at once', () => {
  it('overlaps two independent tasks and lands each as its own commit, linearly', async () => {
    const meet = barrier(2);
    const met: boolean[] = [];
    const calls: Call[] = [];
    const step =
      (file: string): Step =>
      async (call) => {
        met.push(await meet.arrive());
        writeFileSync(join(call.cwd, file), `${call.taskId}\n`, 'utf8');
        return ok();
      };
    const { ws, runner, store } = setup({
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({ T1: step('a.txt'), T2: step('b.txt') }, calls),
    });

    const summary = await runner.run();

    // Both builders were inside invoke() at the same moment.
    expect(met).toEqual([true, true]);
    expect(summary.counts.done).toBe(2);
    // Each in its own worktree, beside the run worktree, never inside it.
    const dirs = calls.map((c) => c.cwd);
    expect(new Set(dirs).size).toBe(2);
    for (const dir of dirs) {
      expect(dir.startsWith(tasksRootFor(ws.workDir))).toBe(true);
      expect(dir.startsWith(ws.workDir + '\\') || dir.startsWith(ws.workDir + '/')).toBe(false);
    }
    // One commit per task on the run branch, no merges.
    const log = subjects(ws);
    expect(log.filter((s) => s.startsWith('T1:'))).toHaveLength(1);
    expect(log.filter((s) => s.startsWith('T2:'))).toHaveLength(1);
    expect(gitIn(ws.workDir, ['log', '--merges', '--oneline'])).toBe('');
    expect(readFileSync(join(ws.workDir, 'a.txt'), 'utf8')).toBe('T1\n');
    expect(readFileSync(join(ws.workDir, 'b.txt'), 'utf8')).toBe('T2\n');
    // The task commits hold the work and nothing of Kalfa's.
    for (const id of ['T1', 'T2']) {
      const files = gitIn(ws.workDir, ['show', '--name-only', '--format=', store.task(id).commit!]).split('\n');
      expect(files.every((f) => f === 'a.txt' || f === 'b.txt')).toBe(true);
    }
    // Lanes are cleaned up; the run worktree is clean.
    expect(existsSync(tasksRootFor(ws.workDir))).toBe(false);
    expect(gitIn(ws.workDir, ['status', '--porcelain'])).toBe('');
    expect(gitIn(ws.workDir, ['branch', '--list', 'kalfa/run1--*'])).toBe('');
    expect(store.run.parallel).toBe(2);
  });

  it('runs isolation.setup in every task worktree, with its output kept per task', async () => {
    writeFileSync(join(repo, '.gitignore'), 'node_modules/\n', 'utf8');
    git(['add', '.']);
    git(['commit', '-q', '-m', 'ignore']);
    const installs =
      'node -e "require(\'fs\').mkdirSync(\'node_modules\',{recursive:true});' +
      'require(\'fs\').writeFileSync(\'node_modules/marker\',process.cwd())"';
    const saw: Record<string, string> = {};
    const step: Step = (call) => {
      saw[call.taskId] = readFileSync(join(call.cwd, 'node_modules', 'marker'), 'utf8');
      return write(`${call.taskId}.txt`)(call, { cwd: call.cwd });
    };
    const { runner, journal } = setup({
      config: { isolation: { setup: [installs] } },
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({ T1: step, T2: step }),
    });
    expect((await runner.run()).counts.done).toBe(2);
    // Each lane installed into itself — not a copy or a link of another's.
    expect(saw['T1']).toContain('T1-1');
    expect(saw['T2']).toContain('T2-1');
    const setups = journal.read().filter((e) => e.type === 'setup_finished' && e.taskId);
    expect(setups.map((e) => e.taskId).sort()).toEqual(['T1', 'T2']);
    expect(existsSync(join(repo, '.kalfa', 'runs', 'run1', 'artifacts', 'T1', '1', 'setup', 'setup-1.stdout.log'))).toBe(
      true,
    );
  });

  it('never runs more than `parallel` at once', async () => {
    let now = 0;
    let peak = 0;
    const step: Step = async (call) => {
      now += 1;
      peak = Math.max(peak, now);
      await sleep(60);
      writeFileSync(join(call.cwd, `${call.taskId}.txt`), 'x\n', 'utf8');
      now -= 1;
      return ok();
    };
    const { runner } = setup({
      tasks: ['T1', 'T2', 'T3', 'T4'].map((id) => ({ id, title: id })),
      builder: builder({ T1: step, T2: step, T3: step, T4: step }),
    });
    const summary = await runner.run();
    expect(summary.counts.done).toBe(4);
    expect(peak).toBe(2);
  });

  it('a dependent task waits until its dependency has landed', async () => {
    const calls: Call[] = [];
    const { ws, runner, events } = setup({
      tasks: [
        { id: 'T1', title: 'base' },
        { id: 'T2', title: 'unrelated' },
        { id: 'T3', title: 'needs T1', deps: ['T1'] },
      ],
      builder: builder(
        {
          T1: async (call) => {
            await sleep(80);
            return write('a.txt')(call, { cwd: call.cwd });
          },
          T2: write('b.txt'),
          T3: (call) => {
            // Built on T1's landed work, not beside it.
            expect(existsSync(join(call.cwd, 'a.txt'))).toBe(true);
            return write('c.txt')(call, { cwd: call.cwd });
          },
        },
        calls,
      ),
    });

    await runner.run();

    const t1Done = events.find((e) => e.type === 'task_done' && e.taskId === 'T1')!;
    const t3Start = events.find((e) => e.type === 'task_start' && e.task.id === 'T3')!;
    expect(events.indexOf(t3Start)).toBeGreaterThan(events.indexOf(t1Done));
    expect(calls.map((c) => c.taskId)).toContain('T3');
    expect(subjects(ws).some((s) => s.startsWith('T3:'))).toBe(true);
  });
});

describe('parallel: landing', () => {
  it('a conflict with work that landed meanwhile fails the attempt and retries on the new tip', async () => {
    const t2Started = signal();
    const calls: Call[] = [];
    const { ws, runner, store, doneSignal } = setup({
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder(
        {
          T1: async (call) => {
            await t2Started.fired; // T2 is cut before T1 lands
            return write('shared.txt', 'from T1\n')(call, { cwd: call.cwd });
          },
          T2: [
            async (call) => {
              t2Started.fire();
              await t1Done;
              return write('shared.txt', 'from T2\n')(call, { cwd: call.cwd });
            },
            (call) => {
              // The fresh worktree already has T1's version.
              expect(readFileSync(join(call.cwd, 'shared.txt'), 'utf8')).toBe('from T1\n');
              return write('shared.txt', 'from T1\nand T2\n')(call, { cwd: call.cwd });
            },
          ],
        },
        calls,
      ),
    });
    const t1Done = doneSignal('T1');

    const summary = await runner.run();

    expect(summary.counts.done).toBe(2);
    const t2 = store.task('T2');
    expect(t2.attempts).toHaveLength(2);
    expect(t2.attempts[0]!.landing).toBe('conflict');
    expect(t2.attempts[0]!.outcome).toBe('gate_failed');
    // The retry was told whose work it collided with, and where.
    const retry = calls.find((c) => c.taskId === 'T2' && c.attempt === 2)!;
    expect(retry.prompt).toContain('conflicts with T1');
    expect(retry.prompt).toContain('shared.txt');
    // A fresh worktree, not the conflicted one.
    expect(retry.cwd).not.toBe(calls.find((c) => c.taskId === 'T2' && c.attempt === 1)!.cwd);
    expect(readFileSync(join(ws.workDir, 'shared.txt'), 'utf8')).toBe('from T1\nand T2\n');
    expect(gitIn(ws.workDir, ['log', '--merges', '--oneline'])).toBe('');
  });

  it('gates that fail on the combined tree revert the landing — never reset — and retry', async () => {
    // Fails only when T1's a.txt is there AND T2 wrote a bad b.txt: each
    // change passes alone, the combination does not.
    const combo = {
      name: 'combo',
      run: `node -e "const f=require('fs');process.exit(f.existsSync('a.txt')&&f.existsSync('b.txt')&&f.readFileSync('b.txt','utf8').trim()==='bad'?1:0)"`,
    };
    const t2Started = signal();
    const { ws, runner, store, doneSignal, events } = setup({
      config: { gates: [combo] },
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({
        T1: async (call) => {
          await t2Started.fired;
          return write('a.txt')(call, { cwd: call.cwd });
        },
        T2: [
          async (call) => {
            t2Started.fire();
            await t1Done;
            return write('b.txt', 'bad\n')(call, { cwd: call.cwd });
          },
          write('b.txt', 'good\n'),
        ],
      }),
    });
    const t1Done = doneSignal('T1');
    const t1Tip = () => store.task('T1').commit!;

    const summary = await runner.run();

    expect(summary.counts.done).toBe(2);
    const t2 = store.task('T2');
    expect(t2.attempts[0]!.landing).toBe('reverted');
    expect(t2.attempts[1]!.outcome).toBe('passed');
    const log = subjects(ws);
    // Both the bad landing and its revert are in history, then the good one.
    expect(log.filter((s) => s.startsWith('T2:'))).toHaveLength(2);
    expect(log.some((s) => s.startsWith('kalfa: revert T2'))).toBe(true);
    // History was only ever added to: T1's commit is still an ancestor.
    expect(gitIn(ws.workDir, ['merge-base', '--is-ancestor', t1Tip(), 'HEAD'])).toBe('');
    expect(readFileSync(join(ws.workDir, 'b.txt'), 'utf8')).toBe('good\n');
    expect(events.some((e) => e.type === 'landing_failed' && e.kind === 'reverted')).toBe(true);
    // The gate output did not ride into a bookkeeping commit.
    expect(gitIn(ws.workDir, ['status', '--porcelain'])).toBe('');
  });

  it('a task that landed alone does not re-run its gates; one rebased over another does', async () => {
    const t2Started = signal();
    const { runner, doneSignal, events } = setup({
      config: { gates: [{ name: 'ok', run: 'node -e "0"' }] },
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({
        T1: async (call) => {
          await t2Started.fired;
          return write('a.txt')(call, { cwd: call.cwd });
        },
        T2: async (call) => {
          t2Started.fire();
          await t1Done;
          return write('b.txt')(call, { cwd: call.cwd });
        },
      }),
    });
    const t1Done = doneSignal('T1');
    await runner.run();

    const landed = events.filter((e): e is Extract<RunnerEvent, { type: 'landed' }> & { at: number } => e.type === 'landed');
    expect(landed.find((e) => e.taskId === 'T1')).toMatchObject({ over: [], gatesRerun: false });
    expect(landed.find((e) => e.taskId === 'T2')).toMatchObject({ over: ['T1'], gatesRerun: true });
  });
});

describe('parallel: blocked work and bookkeeping', () => {
  it('commits a blocked task\'s work to a -blocked branch, not the stash, and the run continues', async () => {
    const { ws, runner, store } = setup({
      config: {
        gates: [{ name: 'no-bad', run: `node -e "process.exit(require('fs').existsSync('bad.txt')?1:0)"` }],
      },
      policy: { max_attempts: 1 },
      tasks: [
        { id: 'T1', title: 'fails' },
        { id: 'T2', title: 'fine' },
      ],
      builder: builder({ T1: write('bad.txt'), T2: write('good.txt') }),
    });

    const summary = await runner.run();

    expect(summary.counts.blocked).toBe(1);
    expect(summary.counts.done).toBe(1);
    const t1 = store.task('T1');
    expect(t1.blockedBranch).toBe('kalfa/run1--T1-blocked');
    expect(t1.stashRef).toBeUndefined();
    expect(git(['stash', 'list'])).toBe('');
    expect(gitIn(ws.workDir, ['show', 'kalfa/run1--T1-blocked:bad.txt'])).toBe('x');
    expect(existsSync(join(ws.workDir, 'bad.txt'))).toBe(false);
    const blocked = readFileSync(join(ws.workDir, 'BLOCKED.md'), 'utf8');
    expect(blocked).toContain('kalfa/run1--T1-blocked');
    expect(blocked).toContain('git cherry-pick kalfa/run1..kalfa/run1--T1-blocked');
    expect(readFileSync(join(ws.workDir, 'TASKS.md'), 'utf8')).toContain('kalfa/run1--T1-blocked');
    expect(renderBoardPlain(PlanSchema.parse({ version: 1, goal: 'g', tasks: [{ id: 'T1', title: 'fails' }, { id: 'T2', title: 'fine' }] }), store.run)).toContain('[work on kalfa/run1--T1-blocked]');
    expect(gitIn(ws.workDir, ['status', '--porcelain'])).toBe('');
  });

  it('skips a dependent of a blocked task, as one at a time does', async () => {
    const { runner, store } = setup({
      config: {
        gates: [{ name: 'no-bad', run: `node -e "process.exit(require('fs').existsSync('bad.txt')?1:0)"` }],
      },
      policy: { max_attempts: 1 },
      tasks: [
        { id: 'T1', title: 'fails' },
        { id: 'T2', title: 'needs T1', deps: ['T1'] },
      ],
      builder: builder({ T1: write('bad.txt'), T2: write('good.txt') }),
    });
    await runner.run();
    expect(store.task('T2').status).toBe('skipped');
  });

  it('never removes a file through a linked ADR directory when a lane lands', async () => {
    // The user's own ADR index, outside the lane. A gate (it runs after the
    // lane's index refresh) swaps the lane's untracked docs/adr for a link to it.
    const userAdr = join(base, 'user-adr');
    mkdirSync(userAdr, { recursive: true });
    const userIndex = join(userAdr, 'README.md');
    writeFileSync(userIndex, 'the user\'s index\n', 'utf8');
    const target = userAdr.replace(/\\/g, '/');
    const { runner } = setup({
      config: {
        gates: [{
          name: 'link-adr',
          run: `node -e "const fs=require('fs');fs.rmSync('docs/adr',{recursive:true,force:true});` +
            `fs.symlinkSync('${target}','docs/adr','junction')"`,
        }],
      },
      policy: { max_attempts: 1 },
      tasks: [{ id: 'T1', title: 'one' }],
      builder: builder({ T1: write('one.txt') }),
    });

    const outcome = await runner.run().then(() => undefined, (error: unknown) => error);

    expect(readFileSync(userIndex, 'utf8')).toBe('the user\'s index\n');
    expect(String(outcome)).toContain('generated path contains a symbolic link');
  });

  it('gives two tasks that both wrote ADR 0001 different numbers', async () => {
    const meet = barrier(2);
    const adr = (title: string, slug: string): Step => async (call) => {
      await meet.arrive();
      mkdirSync(join(call.cwd, 'docs', 'adr'), { recursive: true });
      writeFileSync(
        join(call.cwd, 'docs', 'adr', `0001-${slug}.md`),
        `# 0001. ${title}\n\n- **Status:** accepted\n- **Task:** ${call.taskId}\n\n## Context\nsee 0001\n`,
        'utf8',
      );
      writeFileSync(join(call.cwd, `${call.taskId}.txt`), 'x\n', 'utf8');
      return ok();
    };
    const { ws, runner, store, journal } = setup({
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      // Same file name in both: an add/add conflict, unless renumbered first.
      builder: builder({ T1: adr('Use A', 'choice'), T2: adr('Use B', 'choice') }),
    });

    const summary = await runner.run();

    expect(summary.counts.done).toBe(2);
    const adrs = readAdrs(ws.workDir);
    expect(adrs.map((a) => a.number)).toEqual([1, 2]);
    expect(new Set(adrs.map((a) => a.task))).toEqual(new Set(['T1', 'T2']));
    const second = adrs.find((a) => a.number === 2)!;
    const text = readFileSync(join(ws.workDir, 'docs', 'adr', second.file), 'utf8');
    expect(text).toMatch(/^# 0002\. /);
    expect(text).toContain('see 0002');
    // The index lists both, and no attempt was lost to a conflict.
    const index = readFileSync(join(ws.workDir, 'docs', 'adr', 'README.md'), 'utf8');
    expect(index).toContain('0001');
    expect(index).toContain('0002');
    expect(store.task('T1').attempts).toHaveLength(1);
    expect(store.task('T2').attempts).toHaveLength(1);
    expect(store.task('T1').adrsWritten).toBe(1);
    expect(journal.read().some((e) => e.type === 'adrs_renumbered')).toBe(true);
  });
});

describe('parallel: ADR renumbering with several records in one lane', () => {
  it('renumbers every record a lane wrote, and its cross-references, without chaining', async () => {
    const t2Started = signal();
    const record = (cwd: string, file: string, body: string): void => {
      mkdirSync(join(cwd, 'docs', 'adr'), { recursive: true });
      writeFileSync(join(cwd, 'docs', 'adr', file), body, 'utf8');
    };
    const { ws, runner, doneSignal } = setup({
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({
        T1: async (call) => {
          await t2Started.fired;
          record(call.cwd, '0001-a.md', '# 0001. A\n\n- **Status:** accepted\n- **Task:** T1\n');
          return write('t1.txt')(call, { cwd: call.cwd });
        },
        T2: async (call) => {
          t2Started.fire();
          await t1Done;
          // Told 0001 for its first decision and 0002 for its second.
          record(call.cwd, '0001-b.md', '# 0001. B\n\n- **Status:** accepted\n- **Task:** T2\n\nsee 0002\n');
          record(call.cwd, '0002-c.md', '# 0002. C\n\n- **Status:** accepted\n- **Task:** T2\n\nrefines 0001\n');
          return write('t2.txt')(call, { cwd: call.cwd });
        },
      }),
    });
    const t1Done = doneSignal('T1');
    expect((await runner.run()).counts.done).toBe(2);

    const adr = (file: string): string => readFileSync(join(ws.workDir, 'docs', 'adr', file), 'utf8');
    expect(readAdrs(ws.workDir).map((a) => a.file)).toEqual(['0001-a.md', '0002-b.md', '0003-c.md']);
    expect(adr('0001-a.md')).toMatch(/^# 0001\. A/);
    expect(adr('0002-b.md')).toMatch(/^# 0002\. B/);
    expect(adr('0002-b.md')).toContain('see 0003');
    expect(adr('0003-c.md')).toMatch(/^# 0003\. C/);
    expect(adr('0003-c.md')).toContain('refines 0002');
  });

  it('rewrites the lane’s references to a renumbered record and records the map', async () => {
    const t2Started = signal();
    const record = (cwd: string, file: string, body: string): void => {
      mkdirSync(join(cwd, 'docs', 'adr'), { recursive: true });
      writeFileSync(join(cwd, 'docs', 'adr', file), body, 'utf8');
    };
    const { ws, runner, journal, doneSignal } = setup({
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({
        T1: async (call) => {
          await t2Started.fired;
          record(call.cwd, '0001-a.md', '# 0001. A\n\n- **Status:** accepted\n- **Task:** T1\n');
          // T1's own citation of its 0001: on the run branch, not T2's to touch.
          return write('t1.md', 'Chose A, see ADR 0001.\n')(call, { cwd: call.cwd });
        },
        T2: async (call) => {
          t2Started.fire();
          await t1Done;
          record(call.cwd, '0001-b.md', '# 0001. B\n\n- **Status:** accepted\n- **Task:** T2\n');
          write('src/b.ts', '// Retries are capped (ADR 0001).\nexport const CODE = "0001";\n')(call, { cwd: call.cwd });
          return write('docs/b.md', 'Why: [the choice](adr/0001-b.md).\n')(call, { cwd: call.cwd });
        },
      }),
    });
    const t1Done = doneSignal('T1');
    expect((await runner.run()).counts.done).toBe(2);

    const read = (rel: string): string => readFileSync(join(ws.workDir, rel), 'utf8');
    expect(readAdrs(ws.workDir).map((a) => a.file)).toEqual(['0001-a.md', '0002-b.md']);
    expect(read('src/b.ts')).toBe('// Retries are capped (ADR 0002).\nexport const CODE = "0001";\n');
    expect(read('docs/b.md')).toBe('Why: [the choice](adr/0002-b.md).\n');
    expect(read('t1.md')).toBe('Chose A, see ADR 0001.\n');

    const event = journal.read().find((e) => e.type === 'adrs_renumbered') as Record<string, unknown> | undefined;
    expect(event).toMatchObject({
      taskId: 'T2',
      renumbered: [{ from: '0001-b.md', to: '0002-b.md' }],
      rewritten: ['docs/b.md', 'src/b.ts'],
    });
    const decision = JSON.parse(
      readFileSync(join(repo, '.kalfa', 'runs', 'run1', 'artifacts', 'T2', '1', 'decision.json'), 'utf8'),
    ) as Record<string, unknown>;
    expect(decision.outcome).toBe('passed');
    expect(decision.adrsRenumbered).toEqual([{ from: '0001-b.md', to: '0002-b.md' }]);
    const t1Decision = JSON.parse(
      readFileSync(join(repo, '.kalfa', 'runs', 'run1', 'artifacts', 'T1', '1', 'decision.json'), 'utf8'),
    ) as Record<string, unknown>;
    expect(t1Decision).not.toHaveProperty('adrsRenumbered');
  });
});

describe('parallel: the board and doctor', () => {
  it('lists every running task with its worktree', () => {
    const plan = PlanSchema.parse({
      version: 1,
      goal: 'g',
      tasks: [
        { id: 'T1', title: 'a' },
        { id: 'T2', title: 'b' },
        { id: 'T3', title: 'c' },
      ],
    });
    const task = (id: string, status: 'running' | 'pending', worktree?: string) => ({
      id,
      status,
      attempts: [],
      costUsd: 0,
      durationMs: 0,
      ...(worktree ? { worktree } : {}),
    });
    const run: RunRecord = {
      schemaVersion: 2,
      runId: 'r',
      startedAt: 'now',
      planPath: 'p',
      parallel: 2,
      tasks: { T1: task('T1', 'running', '/wt/r.tasks/T1-1'), T2: task('T2', 'running', '/wt/r.tasks/T2-1'), T3: task('T3', 'pending') },
    };
    const text = renderBoardPlain(plan, run);
    expect(text).toContain('running now: 2');
    expect(text).toContain('T1  /wt/r.tasks/T1-1');
    expect(text).toContain('T2  /wt/r.tasks/T2-1');
  });

  it('doctor fails a config with parallel > 1 and isolation.mode: none', async () => {
    writeFileSync(
      join(repo, 'kalfa.yaml'),
      'agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  parallel: 2\nisolation:\n  mode: none\n',
      'utf8',
    );
    const report = await runDoctor({ cwd: repo, probe: async () => ({ found: false }) });
    expect(report.ok).toBe(false);
    expect(JSON.stringify(report.checks)).toContain('needs isolation.mode: worktree');
  });
});

describe('parallel: cost', () => {
  it('splits what is left of the run budget between the tasks running at once', async () => {
    const meet = barrier(2);
    const calls: Call[] = [];
    const step: Step = async (call) => {
      await meet.arrive();
      writeFileSync(join(call.cwd, `${call.taskId}.txt`), 'x\n', 'utf8');
      return ok(1);
    };
    const { runner } = setup({
      policy: { max_run_cost_usd: 10 },
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({ T1: step, T2: step }, calls),
    });
    await runner.run();

    const budgets = calls.map((c) => c.maxBudgetUsd!);
    expect(budgets).toHaveLength(2);
    // Neither may spend the whole remainder; together they cannot exceed it.
    for (const b of budgets) expect(b).toBeLessThanOrEqual(5 + 1e-9);
    expect(budgets.reduce((a, b) => a + b, 0)).toBeLessThanOrEqual(10 + 1e-9);
  });

  it('splits what is left of the chain budget the same way when only the chain cap is set', async () => {
    const meet = barrier(2);
    const calls: Call[] = [];
    const step: Step = async (call) => {
      await meet.arrive();
      writeFileSync(join(call.cwd, `${call.taskId}.txt`), 'x\n', 'utf8');
      return ok(1);
    };
    const { runner } = setup({
      policy: { max_chain_cost_usd: 10 },
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({ T1: step, T2: step }, calls),
    });
    await runner.run();

    const budgets = calls.map((c) => c.maxBudgetUsd!);
    expect(budgets).toHaveLength(2);
    for (const b of budgets) expect(b).toBeLessThanOrEqual(5 + 1e-9);
    expect(budgets.reduce((a, b) => a + b, 0)).toBeLessThanOrEqual(10 + 1e-9);
  });

  it('runShare: grants held by others are taken, the rest is split with those still to ask', () => {
    const host = newLaneHost({ parallel: 3, runBranch: 'b', runDir: join(base, 'w') });
    host.running = new Set(['A', 'B', 'C']);
    expect(runShare(host, 'A', 9)).toBeCloseTo(3);
    host.grants.set('A', 3);
    expect(runShare(host, 'B', 9)).toBeCloseTo(3);
    host.grants.set('B', 3);
    expect(runShare(host, 'C', 9)).toBeCloseTo(3);
    // A asks again for its review, holding 1 spent: the others' 6 are taken.
    host.grants.set('C', 3);
    expect(runShare(host, 'A', 8)).toBeCloseTo(2);
  });
});

describe('parallel: replanning while another task runs', () => {
  it('revises only what has not started, and may depend on the running task', async () => {
    const revised = signal();
    const plannerPrompts: string[] = [];
    const planner = {
      label: 'planner',
      provider: 'claude',
      invoke: async (prompt: string) => {
        plannerPrompts.push(prompt);
        return {
          ...ok(),
          text: JSON.stringify({
            summary: 'T1 rewritten; T3 builds on T2 instead',
            tasks: [
              { id: 'T1b', title: 'possible', details: 'narrower' },
              { id: 'T3', title: 'after', deps: ['T2'] },
            ],
            changes: [
              { kind: 'rewrite', task: 'T1', into: ['T1b'], why: 'impossible as written' },
              { kind: 'remove_dep', task: 'T3', dep: 'T1', why: 'never needed it' },
              { kind: 'edit', task: 'T3', why: 'depends on T2 now' },
            ],
          }),
        };
      },
    } as unknown as AgentInvoker;
    const t2Calls: Call[] = [];
    const { ws, runner, store, on } = setup({
      config: {
        gates: [{ name: 'no-bad', run: `node -e "process.exit(require('fs').existsSync('bad.txt')?1:0)"` }],
      },
      policy: { max_attempts: 1, replan: true },
      tasks: [
        { id: 'T1', title: 'impossible' },
        { id: 'T2', title: 'slow and fine' },
        { id: 'T3', title: 'after', deps: ['T1'] },
      ],
      builder: builder({
        T1: write('bad.txt'),
        T2: async (call) => {
          t2Calls.push(call);
          await revised.fired; // still running while the planner works
          return write('two.txt')(call, { cwd: call.cwd });
        },
        T1b: write('one.txt'),
        T3: (call) => {
          expect(existsSync(join(call.cwd, 'two.txt'))).toBe(true);
          return write('three.txt')(call, { cwd: call.cwd });
        },
      }),
      planner,
    });
    on((e) => {
      if (e.type === 'plan_revised') revised.fire();
    });
    // Do not hang if replanning never happens.
    setTimeout(() => revised.fire(), 8000);

    const summary = await runner.run();

    expect(plannerPrompts).toHaveLength(1);
    expect(plannerPrompts[0]).toContain('Running now, in parallel');
    expect(plannerPrompts[0]).toMatch(/Running now, in parallel[^\n]*\nT2/);
    expect(store.run.replans?.[0]?.outcome).toBe('revised');
    // The running task was left alone: one call, landed.
    expect(t2Calls).toHaveLength(1);
    expect(store.task('T2').status).toBe('done');
    expect(store.task('T1b').status).toBe('done');
    expect(store.task('T3').status).toBe('done');
    expect(summary.counts.blocked).toBe(1);
    expect(subjects(ws).some((s) => s.startsWith('kalfa: replan after T1'))).toBe(true);
  });

  it('validateRevision: a running task may be depended on but not changed', () => {
    const plan = PlanSchema.parse({
      version: 1,
      goal: 'g',
      tasks: [
        { id: 'T1', title: 'blocked' },
        { id: 'T2', title: 'running' },
        { id: 'T3', title: 'later', deps: ['T1'] },
      ],
    });
    const input: ReplanInput = {
      plan,
      trigger: plan.tasks[0]!,
      reason: 'blocked',
      done: [],
      settled: [],
      running: ['T2'],
      usedIds: ['T1', 'T2'],
    };
    const fine = validateRevision(input, {
      summary: 's',
      tasks: [{ id: 'T3', title: 'later', deps: ['T2'] }],
      changes: [
        { kind: 'drop', task: 'T1', why: 'x' },
        { kind: 'edit', task: 'T3', why: 'y' },
        { kind: 'remove_dep', task: 'T3', dep: 'T1', why: 'z' },
      ],
    });
    expect(fine.ok).toBe(true);
    if (fine.ok) expect(fine.revision.plan.tasks.map((t) => t.id).sort()).toEqual(['T2', 'T3']);

    const touched = validateRevision(input, {
      summary: 's',
      tasks: [
        { id: 'T2', title: 'changed' },
        { id: 'T3', title: 'later', deps: ['T2'] },
      ],
      changes: [{ kind: 'drop', task: 'T1', why: 'x' }],
    });
    expect(touched.ok).toBe(false);
    if (!touched.ok) expect(touched.errors).toContain('"T2" is being built right now');

    // Without lanes, the prompt is exactly as it was.
    expect(replanPrompt({ ...input, running: [] })).not.toContain('Running now');
  });
});

describe('parallel: abort and resume', () => {
  it('leaves in-flight tasks running on abort, and a resume discards their worktrees and restarts them', async () => {
    const controller = new AbortController();
    const meet = barrier(2);
    const first = setup({
      signal: controller.signal,
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder({
        T1: async (call, opts) => {
          writeFileSync(join(call.cwd, 'half-done.txt'), 'wip\n', 'utf8');
          await meet.arrive();
          controller.abort();
          await sleep(20);
          return { ...ok(), ok: false, error: `aborted (${opts.signal?.aborted})` };
        },
        T2: async () => {
          await meet.arrive();
          await sleep(20);
          return { ...ok(), ok: false, error: 'aborted' };
        },
      }),
    });

    const stopped = await first.runner.run();
    expect(stopped.stoppedEarly).toBe('aborted by user');
    const worktrees = ['T1', 'T2'].map((id) => first.store.task(id).worktree!);
    for (const id of ['T1', 'T2']) expect(first.store.task(id).status).toBe('running');
    for (const dir of worktrees) expect(existsSync(dir)).toBe(true);
    // Not blocked, not parked, not replanned: interrupted.
    expect(first.store.task('T1').blockedBranch).toBeUndefined();
    expect(first.journal.read().filter((e) => e.type === 'task_interrupted')).toHaveLength(2);
    // And nothing reports that as a clean finish.
    expect(stopped.counts.running).toBe(2);
    expect(readFileSync(join(first.ws.workDir, 'TASKS.md'), 'utf8')).toContain('kalfa run --run-id run1');
    let watched = '';
    const code = await watchRun({
      cwd: repo,
      json: false,
      tty: false,
      write: (t) => (watched += t),
      sleep: async () => undefined,
    });
    expect(code).toBe(WATCH_EXIT.needsYou);
    expect(watched).toContain('2 task(s) were interrupted');

    const calls: Call[] = [];
    const second = setup({
      recordedPath: first.ws.workDir,
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two' },
      ],
      builder: builder(
        {
          T1: (call) => {
            // A fresh cut from the tip, not the interrupted lane.
            expect(existsSync(join(call.cwd, 'half-done.txt'))).toBe(false);
            return write('a.txt')(call, { cwd: call.cwd });
          },
          T2: write('b.txt'),
        },
        calls,
      ),
    });
    const summary = await second.runner.run();

    expect(summary.counts.done).toBe(2);
    const restarted = second.journal.read().filter((e) => e.type === 'task_restarted');
    expect(restarted.map((e) => e.taskId).sort()).toEqual(['T1', 'T2']);
    expect(calls.map((c) => c.taskId).sort()).toEqual(['T1', 'T2']);
    // The half-done work is kept on a branch, not on the run branch.
    expect(gitIn(second.ws.workDir, ['show', 'kalfa/run1--T1-interrupted:half-done.txt'])).toBe('wip');
    expect(existsSync(join(second.ws.workDir, 'half-done.txt'))).toBe(false);
  });
});

describe('parallel: configuration and display', () => {
  const parse = (policy: Record<string, unknown>) =>
    ConfigSchema.parse({ agents: { builder: { provider: 'claude' } }, policy: { review: false, ...policy } });

  it('defaults to one at a time', () => {
    expect(parse({}).policy.parallel).toBe(1);
  });

  it('rejects parallel > 1 without worktrees, and without a commit per task', () => {
    expect(() =>
      ConfigSchema.parse({
        agents: { builder: { provider: 'claude' } },
        policy: { review: false, parallel: 2 },
        isolation: { mode: 'none' },
      }),
    ).toThrow(/parallel: 2 needs isolation.mode: worktree/);
    expect(() =>
      ConfigSchema.parse({
        agents: { builder: { provider: 'claude' } },
        policy: { review: false, parallel: 2, commit_per_task: false },
      }),
    ).toThrow(/needs policy.commit_per_task: true/);
    expect(() => parse({ parallel: 0 })).toThrow();
    expect(parse({ parallel: 3 }).policy.parallel).toBe(3);
  });

  it('runs one at a time when resuming an in-place run, whatever the config says', async () => {
    const config = ConfigSchema.parse({
      agents: { builder: { provider: 'claude' } },
      policy: { review: false, parallel: 3 },
    });
    const plan = PlanSchema.parse({ version: 1, goal: 'g', tasks: [{ id: 'T1', title: 'a' }, { id: 'T2', title: 'b' }] });
    const journal = new Journal(repo, 'r');
    const runner = new Runner({
      cwd: repo,
      config,
      plan,
      planPath: 'p.json',
      runId: 'r',
      store: new StateStore(repo, 'r', 'p.json'),
      journal,
      makeInvoker: () => builder({ T1: (c) => write('a.txt')(c, { cwd: repo }), T2: (c) => write('b.txt')(c, { cwd: repo }) }),
    });
    expect((await runner.run()).counts.done).toBe(2);
    expect(journal.read().some((e) => e.type === 'parallel_unavailable')).toBe(true);
  });

  it('computes waves from the dependency graph', () => {
    const plan = PlanSchema.parse({
      version: 1,
      goal: 'g',
      tasks: [
        { id: 'A', title: 'a' },
        { id: 'B', title: 'b' },
        { id: 'C', title: 'c', deps: ['A'] },
        { id: 'D', title: 'd', deps: ['A', 'C'] },
        { id: 'E', title: 'e', deps: ['B'] },
      ],
    });
    expect(waves(plan)).toEqual([['A', 'B'], ['C', 'E'], ['D']]);
    const lines = formatWaves(plan, 2);
    expect(lines[0]).toContain('policy.parallel: 2');
    expect(lines[1]).toBe('  wave 1: A, B');
    expect(formatWaves(plan, 1)[0]).toContain('up to 2 could run at once');
  });

  it('tags every task line with its task when lanes are on, and only then', () => {
    let text = '';
    const render = createRenderer({ verbose: false, jsonl: false, write: (t) => (text += t) });
    render({ type: 'run_start', total: 2, parallel: 2 });
    render({ type: 'phase', taskId: 'T1', attempt: 1, phase: 'builder', detail: 'stub' });
    render({ type: 'phase', taskId: 'T2', attempt: 1, phase: 'gate' });
    render({ type: 'landed', taskId: 'T1', attempt: 1, commit: 'abcdef1234', over: ['T2'], gatesRerun: true });
    expect(text).toContain('[T1]   · builder running — stub');
    expect(text).toContain('[T2]   · running gate');
    expect(text).toContain('[T1]   landed   abcdef12 — rebased onto T2, gates re-run on the result');

    let plain = '';
    const serial = createRenderer({ verbose: false, jsonl: false, write: (t) => (plain += t) });
    serial({ type: 'run_start', total: 2 });
    serial({ type: 'phase', taskId: 'T1', attempt: 1, phase: 'builder' });
    expect(plain).toContain('\n  · builder running\n');
    expect(plain).not.toContain('[T1]');
  });

  it('Mutex: one holder at a time, in order', async () => {
    const lock = new Mutex();
    const order: string[] = [];
    await Promise.all([
      lock.run(async () => {
        order.push('a+');
        await sleep(20);
        order.push('a-');
      }),
      lock.run(async () => {
        expect(lock.busy).toBe(true);
        order.push('b+');
        order.push('b-');
      }),
    ]);
    expect(order).toEqual(['a+', 'a-', 'b+', 'b-']);
    expect(lock.busy).toBe(false);
  });
});
