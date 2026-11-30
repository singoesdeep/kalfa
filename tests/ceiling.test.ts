import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { AgentInvoker, InvokeOptions } from '../src/agents/provider.js';
import { ConfigSchema, DEFAULT_DENY_COMMANDS } from '../src/config/schema.js';
import { Journal } from '../src/journal/journal.js';
import { PlanSchema } from '../src/plan/schema.js';
import { Runner } from '../src/runner/runner.js';
import { StateStore } from '../src/state/store.js';
import type { AgentRun } from '../src/types.js';

/**
 * The cost ceiling used to be checked between tasks and nowhere else, so one
 * task's retries and reviews could spend straight through it. These pin the
 * checks that now happen before every attempt and every review, and that a
 * ceiling hit mid-task ends the run the way an interrupted task does: work
 * stashed, task blocked, `stoppedEarly` saying why.
 */

let repo: string;
const git = (args: string[]): string => execFileSync('git', args, { cwd: repo, encoding: 'utf8' }).trim();

beforeEach(() => {
  repo = mkdtempSync(join(tmpdir(), 'kalfa-ceiling-'));
  git(['init', '-q']);
  git(['config', 'user.email', 'test@example.com']);
  git(['config', 'user.name', 'Test']);
  git(['config', 'commit.gpgsign', 'false']);
  writeFileSync(join(repo, 'seed.txt'), 'seed\n', 'utf8');
  git(['add', '.']);
  git(['commit', '-q', '-m', 'seed']);
});
afterEach(() => rmSync(repo, { recursive: true, force: true }));

/** A stub that records the options each call received. */
function recorder(step: (call: number) => AgentRun): { agent: AgentInvoker; calls: InvokeOptions[] } {
  const calls: InvokeOptions[] = [];
  const agent = {
    label: 'stub',
    provider: 'claude',
    invoke: async (_prompt: string, opts: InvokeOptions) => {
      calls.push(opts);
      return step(calls.length);
    },
  } as unknown as AgentInvoker;
  return { agent, calls };
}

/** A builder that edits a file and reports `cost`. */
const building = (cost: number, extra: Partial<AgentRun> = {}) => (call: number): AgentRun => {
  writeFileSync(join(repo, 'work.txt'), `attempt ${call}\n`, 'utf8');
  return { text: 'done', ok: true, costUsd: cost, costKnown: true, durationMs: 1, toolEventsSupported: true, ...extra };
};

const cleanReview = (): AgentRun => ({
  text: '{"findings":[]}',
  ok: true,
  costUsd: 0,
  costKnown: true,
  durationMs: 1,
  toolEventsSupported: false,
});

function harness(
  configOver: Record<string, unknown>,
  tasks: Array<Record<string, unknown>>,
  invokers: { builder: AgentInvoker; reviewer?: AgentInvoker },
) {
  const config = ConfigSchema.parse({
    agents: { builder: { provider: 'claude' }, ...(invokers.reviewer ? { reviewer: { provider: 'codex' } } : {}) },
    gates: [],
    ...configOver,
    policy: { review: Boolean(invokers.reviewer), ...((configOver['policy'] as object) ?? {}) },
  });
  const plan = PlanSchema.parse({ version: 1, goal: 'test', tasks });
  const store = new StateStore(repo, 'testrun', 'plan.json');
  const journal = new Journal(repo, 'testrun');
  const runner = new Runner({
    cwd: repo,
    config,
    plan,
    planPath: 'plan.json',
    runId: 'testrun',
    store,
    journal,
    makeInvoker: (role) => (role === 'builder' ? invokers.builder : invokers.reviewer!),
  });
  return { runner, store };
}

describe('the run ceiling is checked before every attempt', () => {
  it('stops retrying once the run has spent its ceiling, and says so', async () => {
    const builder = recorder(building(0.01));
    const { runner, store } = harness(
      {
        gates: [{ name: 'fails', run: 'exit 1' }],
        policy: { max_attempts: 3, max_run_cost_usd: 0.015 },
      },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
    );

    const summary = await runner.run();

    // Attempt 2 still had half a cent left; attempt 3 had nothing.
    expect(builder.calls).toHaveLength(2);
    expect(summary.stoppedEarly).toMatch(/run cost ceiling/);
    expect(store.task('T1').status).toBe('blocked');
    expect(store.task('T1').reason).toMatch(/cost ceiling/);
    // Interrupted work is stashed, the same as any blocked task's.
    expect(store.task('T1').stashRef).toBeTruthy();
    expect(git(['status', '--porcelain'])).toBe('');
  });

  it('hands each claude call what is left as its own hard limit', async () => {
    const builder = recorder(building(0.01));
    const { runner } = harness(
      { gates: [{ name: 'fails', run: 'exit 1' }], policy: { max_attempts: 2, max_run_cost_usd: 0.05 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
    );
    await runner.run();
    expect(builder.calls[0]?.maxBudgetUsd).toBeCloseTo(0.05, 10);
    expect(builder.calls[1]?.maxBudgetUsd).toBeCloseTo(0.04, 10);
  });

  it('passes no budget at all when no ceiling is configured', async () => {
    const builder = recorder(building(0.01));
    const { runner } = harness({}, [{ id: 'T1', title: 'only' }], { builder: builder.agent });
    await runner.run();
    expect(builder.calls[0]?.maxBudgetUsd).toBeUndefined();
  });
});

describe('the run ceiling is checked before every review', () => {
  it('does not start a review the run cannot afford, and keeps the builder spend', async () => {
    const builder = recorder(building(0.01));
    const reviewer = recorder(cleanReview);
    const { runner, store } = harness(
      { policy: { max_run_cost_usd: 0.01 } },
      [
        { id: 'T1', title: 'first' },
        { id: 'T2', title: 'second' },
      ],
      { builder: builder.agent, reviewer: reviewer.agent },
    );

    const summary = await runner.run();

    expect(reviewer.calls).toHaveLength(0);
    expect(store.totalCostUsd()).toBeCloseTo(0.01, 10);
    expect(store.task('T1').status).toBe('blocked');
    expect(store.task('T1').reason).toMatch(/run cost ceiling/);
    expect(store.task('T1').stashRef).toBeTruthy();
    // The board says why there are no findings, not "the reviewer could not be read".
    expect(store.task('T1').attempts[0]?.stoppedBy).toBe('cost_ceiling');
    expect(readFileSync(join(repo, 'TASKS.md'), 'utf8')).toContain('stopped by the cost ceiling before review');
    // The run stopped: the second task never started.
    expect(store.run.tasks['T2']).toBeUndefined();
    expect(summary.stoppedEarly).toMatch(/run cost ceiling/);
  });

  it('gives the reviewer the remainder after the builder', async () => {
    const builder = recorder(building(0.01));
    const reviewer = recorder(cleanReview);
    const { runner } = harness(
      { policy: { max_run_cost_usd: 0.05 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent, reviewer: reviewer.agent },
    );
    await runner.run();
    expect(reviewer.calls[0]?.maxBudgetUsd).toBeCloseTo(0.04, 10);
  });
});

describe('a ceiling hit by the agent itself', () => {
  // claude stopped at its --max-budget-usd. Another attempt would be stopped
  // again; that is the ceiling, not a code failure to retry.
  it('does not retry a builder that stopped at its budget', async () => {
    const builder = recorder(
      building(0.02, { ok: false, budgetExceeded: true, error: 'the agent reached the cost budget' }),
    );
    const { runner, store } = harness(
      { policy: { max_attempts: 3, max_run_cost_usd: 0.05 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
    );
    const summary = await runner.run();
    expect(builder.calls).toHaveLength(1);
    expect(store.task('T1').status).toBe('blocked');
    expect(summary.stoppedEarly).toMatch(/run cost ceiling/);
  });
});

describe('the task ceiling', () => {
  it('blocks the task that reaches it and lets the run carry on', async () => {
    let call = 0;
    const builder = recorder(() => {
      call += 1;
      writeFileSync(join(repo, call <= 2 ? 'a.txt' : 'b.txt'), `${call}\n`, 'utf8');
      return { text: 'done', ok: true, costUsd: 0.01, costKnown: true, durationMs: 1, toolEventsSupported: true };
    });
    const { runner, store } = harness(
      {
        gates: [{ name: 'only-b', run: 'node -e "process.exit(require(\'fs\').existsSync(\'b.txt\')?0:1)"' }],
        policy: { max_attempts: 3, max_task_cost_usd: 0.015 },
      },
      [
        { id: 'T1', title: 'expensive' },
        { id: 'T2', title: 'cheap' },
      ],
      { builder: builder.agent },
    );

    const summary = await runner.run();

    expect(store.task('T1').status).toBe('blocked');
    expect(store.task('T1').reason).toMatch(/task cost ceiling/);
    expect(store.task('T1').attempts).toHaveLength(2);
    expect(store.task('T2').status).toBe('done');
    expect(summary.stoppedEarly).toBeUndefined();
  });
});

describe('the builder is mechanically denied irreversible commands', () => {
  it('receives the deny list on every call, and none when it is switched off', async () => {
    const on = recorder(building(0));
    await harness({}, [{ id: 'T1', title: 'only' }], { builder: on.agent }).runner.run();
    expect(on.calls[0]?.denyCommands).toEqual(DEFAULT_DENY_COMMANDS);

    rmSync(join(repo, '.kalfa'), { recursive: true, force: true });
    const off = recorder(building(0));
    const second = harness({ policy: { deny_commands: [] } }, [{ id: 'T9', title: 'other' }], {
      builder: off.agent,
    });
    await second.runner.run();
    expect(off.calls[0]?.denyCommands).toEqual([]);
  });
});

describe('cost quality reaches the run record', () => {
  it('marks a run with an estimated cost, without calling it incomplete', async () => {
    const builder = recorder(building(0.01));
    const reviewer = recorder(() => ({ ...cleanReview(), costUsd: 0.02, costQuality: 'estimated' as const }));
    const { runner, store } = harness({}, [{ id: 'T1', title: 'only' }], {
      builder: builder.agent,
      reviewer: reviewer.agent,
    });
    await runner.run();
    expect(store.run.costEstimated).toBe(true);
    expect(store.run.costIncomplete).toBeUndefined();
    expect(store.totalCostUsd()).toBeCloseTo(0.03, 10);
  });
});
