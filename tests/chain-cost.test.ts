import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { AgentInvoker, InvokeOptions } from '../src/agents/provider.js';
import { renderStatus, showStatus } from '../src/cli/status.js';
import { ConfigSchema } from '../src/config/schema.js';
import { Journal } from '../src/journal/journal.js';
import { PlanSchema } from '../src/plan/schema.js';
import { Runner, type RunnerEvent } from '../src/runner/runner.js';
import { ancestorCost } from '../src/state/chain.js';
import { ensureStateDir } from '../src/state/dir.js';
import { readStateFile } from '../src/state/schema.js';
import { StateStore, readRunRecord } from '../src/state/store.js';
import type { AgentRun } from '../src/types.js';

/**
 * SPEC W6: `policy.max_chain_cost_usd` caps a run plus every ancestor reached
 * through `parentRunId`. Ancestor state is injected as files under the temp
 * repo's `.kalfa/runs/<id>/state.json` (ADR 0014); nothing here touches a real
 * `.kalfa/`.
 */

const FIXTURES = fileURLToPath(new URL('./fixtures/state/', import.meta.url));

let repo: string;
const git = (args: string[]): string => execFileSync('git', args, { cwd: repo, encoding: 'utf8' }).trim();

beforeEach(() => {
  repo = mkdtempSync(join(tmpdir(), 'kalfa-chain-'));
  git(['init', '-q']);
  git(['config', 'user.email', 'test@example.com']);
  git(['config', 'user.name', 'Test']);
  git(['config', 'commit.gpgsign', 'false']);
  writeFileSync(join(repo, 'seed.txt'), 'seed\n', 'utf8');
  git(['add', '.']);
  git(['commit', '-q', '-m', 'seed']);
});
afterEach(() => rmSync(repo, { recursive: true, force: true }));

/** Write an ancestor run's state where a chain walk looks for it. */
function ancestor(runId: string, costUsd: number, parentRunId?: string): void {
  const dir = join(repo, '.kalfa', 'runs', runId);
  mkdirSync(dir, { recursive: true });
  writeFileSync(
    join(dir, 'state.json'),
    JSON.stringify({
      schemaVersion: 2,
      runId,
      startedAt: '2026-12-01T00:00:00.000Z',
      finishedAt: '2026-12-01T01:00:00.000Z',
      planPath: 'kalfa.plan.json',
      ...(parentRunId ? { parentRunId } : {}),
      tasks: { A: { id: 'A', status: 'done', attempts: [], costUsd, durationMs: 0 } },
      replans: [],
    }),
    'utf8',
  );
}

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

const building = (cost: number) => (call: number): AgentRun => {
  writeFileSync(join(repo, 'work.txt'), `attempt ${call}\n`, 'utf8');
  return { text: 'done', ok: true, costUsd: cost, costKnown: true, durationMs: 1, toolEventsSupported: true };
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
  parentRunId?: string,
) {
  const config = ConfigSchema.parse({
    agents: { builder: { provider: 'claude' }, ...(invokers.reviewer ? { reviewer: { provider: 'codex' } } : {}) },
    gates: [],
    ...configOver,
    policy: { review: Boolean(invokers.reviewer), ...((configOver['policy'] as object) ?? {}) },
  });
  const plan = PlanSchema.parse({ version: 1, goal: 'test', ...(parentRunId ? { parentRunId } : {}), tasks });
  const store = new StateStore(repo, 'testrun', 'plan.json');
  const journal = new Journal(repo, 'testrun');
  const events: RunnerEvent[] = [];
  const runner = new Runner({
    cwd: repo,
    config,
    plan,
    planPath: 'plan.json',
    runId: 'testrun',
    store,
    journal,
    onEvent: (event) => void events.push(event),
    makeInvoker: (role) => (role === 'builder' ? invokers.builder : invokers.reviewer!),
  });
  return { runner, store, events };
}

const failingGate = { gates: [{ name: 'fails', run: 'exit 1' }] };

describe('parentRunId in run state', () => {
  it('is copied from the plan when the run starts', async () => {
    ancestor('parent', 0);
    const builder = recorder(building(0.01));
    const { runner, store } = harness({}, [{ id: 'T1', title: 'only' }], { builder: builder.agent }, 'parent');
    await runner.run();
    expect(store.run.parentRunId).toBe('parent');
    expect(readRunRecord(repo)?.parentRunId).toBe('parent');
  });

  it('is absent for a plan without one, and old state still loads', async () => {
    const builder = recorder(building(0.01));
    const { runner, store } = harness({}, [{ id: 'T1', title: 'only' }], { builder: builder.agent });
    await runner.run();
    expect(store.run.parentRunId).toBeUndefined();

    const fixture = readStateFile(join(FIXTURES, 'interrupted-run.state.json'));
    expect(fixture?.record.runId).toBe('20261201-152808');
    expect(fixture?.record.parentRunId).toBeUndefined();
  });

  it('keeps the parent recorded at start on a resume whose plan dropped it', async () => {
    ancestor('parent', 0);
    const builder = recorder(building(0.01));
    const first = harness(failingGate, [{ id: 'T1', title: 'only' }], { builder: builder.agent }, 'parent');
    await first.runner.run();
    const resumed = harness(failingGate, [{ id: 'T1', title: 'only' }], { builder: builder.agent });
    await resumed.runner.run();
    expect(resumed.store.run.parentRunId).toBe('parent');
  });
});

describe('the chain ceiling', () => {
  it('stops attempts once this run plus its ancestors reach it, naming the chain cap', async () => {
    ancestor('parent', 0.04);
    const builder = recorder(building(0.01));
    const { runner, store } = harness(
      { ...failingGate, policy: { max_attempts: 3, max_chain_cost_usd: 0.05 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
      'parent',
    );
    const summary = await runner.run();

    expect(builder.calls).toHaveLength(1);
    // What the chain has left is the invocation's own hard limit.
    expect(builder.calls[0]?.maxBudgetUsd).toBeCloseTo(0.01, 10);
    expect(summary.stoppedEarly).toBe('chain cost ceiling $0.05 reached');
    expect(store.task('T1').status).toBe('blocked');
    expect(store.task('T1').reason).toMatch(/chain cost ceiling/);
    expect(store.task('T1').stashRef).toBeTruthy();
    expect(git(['status', '--porcelain'])).toBe('');
  });

  it('does not start a review the chain cannot afford, and stops the run', async () => {
    ancestor('parent', 0.04);
    const builder = recorder(building(0.01));
    const reviewer = recorder(cleanReview);
    const { runner, store } = harness(
      { policy: { max_chain_cost_usd: 0.05 } },
      [
        { id: 'T1', title: 'first' },
        { id: 'T2', title: 'second' },
      ],
      { builder: builder.agent, reviewer: reviewer.agent },
      'parent',
    );
    const summary = await runner.run();

    expect(reviewer.calls).toHaveLength(0);
    expect(store.task('T1').status).toBe('blocked');
    expect(store.task('T1').reason).toMatch(/chain cost ceiling/);
    expect(store.task('T1').attempts[0]?.stoppedBy).toBe('cost_ceiling');
    expect(store.run.tasks['T2']).toBeUndefined();
    expect(summary.stoppedEarly).toMatch(/chain cost ceiling/);
  });

  it('starts nothing when the ancestors alone have spent it', async () => {
    ancestor('parent', 0.05);
    const builder = recorder(building(0.01));
    const { runner } = harness(
      { policy: { max_chain_cost_usd: 0.05 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
      'parent',
    );
    const summary = await runner.run();
    expect(builder.calls).toHaveLength(0);
    expect(summary.stoppedEarly).toBe('chain cost ceiling $0.05 reached');
  });

  it('does not retry a builder that stopped at a budget the chain cap set', async () => {
    ancestor('parent', 0.02);
    const builder = recorder((call) => ({
      ...building(0.02)(call),
      ok: false,
      budgetExceeded: true,
      error: 'the agent reached the cost budget',
    }));
    const { runner, store } = harness(
      { policy: { max_attempts: 3, max_run_cost_usd: 1, max_chain_cost_usd: 0.05 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
      'parent',
    );
    const summary = await runner.run();
    expect(builder.calls).toHaveLength(1);
    expect(builder.calls[0]?.maxBudgetUsd).toBeCloseTo(0.03, 10);
    expect(store.task('T1').status).toBe('blocked');
    expect(summary.stoppedEarly).toMatch(/chain cost ceiling \$0\.05/);
  });

  it('follows parentRunId through every readable ancestor', async () => {
    ancestor('parent', 0.01, 'grandparent');
    ancestor('grandparent', 0.02);
    const builder = recorder(building(0.001));
    const { runner } = harness(
      { policy: { max_chain_cost_usd: 0.05 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
      'parent',
    );
    await runner.run();
    expect(builder.calls[0]?.maxBudgetUsd).toBeCloseTo(0.02, 10);
  });

  it('counts a missing ancestor as $0 and warns once', async () => {
    const builder = recorder(building(0.01));
    const { runner, events } = harness(
      { ...failingGate, policy: { max_attempts: 3, max_chain_cost_usd: 0.05 } },
      [
        { id: 'T1', title: 'first' },
        { id: 'T2', title: 'second' },
      ],
      { builder: builder.agent },
      'gone',
    );
    await runner.run();

    expect(builder.calls[0]?.maxBudgetUsd).toBeCloseTo(0.05, 10);
    expect(builder.calls.length).toBeGreaterThan(1);
    const warnings = events.filter((e) => e.type === 'chain_ancestor_missing');
    expect(warnings).toEqual([{ type: 'chain_ancestor_missing', runId: 'gone' }]);
    const journal = readFileSync(join(repo, '.kalfa', 'journal.jsonl'), 'utf8');
    expect(journal.split('\n').filter((line) => line.includes('"chain_ancestor_missing"'))).toHaveLength(1);
  });

  it('applies to a run with no parent as the run alone', async () => {
    const builder = recorder(building(0.01));
    const { runner } = harness(
      { ...failingGate, policy: { max_attempts: 3, max_chain_cost_usd: 0.015 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
    );
    const summary = await runner.run();
    expect(builder.calls).toHaveLength(2);
    expect(summary.stoppedEarly).toMatch(/chain cost ceiling/);
  });

  it('leaves the run ceiling named when it is the one reached', async () => {
    ancestor('parent', 0.01);
    const builder = recorder(building(0.01));
    const { runner } = harness(
      { ...failingGate, policy: { max_attempts: 3, max_run_cost_usd: 0.015, max_chain_cost_usd: 1 } },
      [{ id: 'T1', title: 'only' }],
      { builder: builder.agent },
      'parent',
    );
    const summary = await runner.run();
    expect(builder.calls[0]?.maxBudgetUsd).toBeCloseTo(0.015, 10);
    expect(summary.stoppedEarly).toMatch(/run cost ceiling/);
  });

  it('is not read at all when not configured', async () => {
    const builder = recorder(building(0.01));
    const { runner, events } = harness({}, [{ id: 'T1', title: 'only' }], { builder: builder.agent }, 'gone');
    await runner.run();
    expect(builder.calls[0]?.maxBudgetUsd).toBeUndefined();
    expect(events.some((e) => e.type === 'chain_ancestor_missing')).toBe(false);
  });
});

describe('ancestor state', () => {
  it('is kept in the run directory when a new run replaces it', () => {
    const old = new StateStore(repo, 'old-run', 'plan.json');
    old.setRunMeta({ parentRunId: 'older' });
    old.addAttempt('T1', {
      attempt: 1,
      agentCostUsd: 0.25,
      reviewCostUsd: 0,
      durationMs: 1,
      gates: [],
      reviewFindings: 0,
      blockingFindings: 0,
      outcome: 'passed',
    });
    ancestor('older', 0.5);

    const next = new StateStore(repo, 'new-run', 'plan.json');
    next.setRunMeta({ parentRunId: 'old-run' });

    expect(existsSync(join(repo, '.kalfa', 'runs', 'old-run', 'state.json'))).toBe(true);
    expect(readRunRecord(repo)?.runId).toBe('new-run');
    const chain = ancestorCost(repo, 'old-run');
    expect(chain.costUsd).toBeCloseTo(0.75, 10);
    expect(chain.found).toEqual(['old-run', 'older']);
    expect(chain.missing).toEqual([]);
  });

  it('stops at a chain that loops back on itself', () => {
    ancestor('a', 0.1, 'b');
    ancestor('b', 0.2, 'a');
    const chain = ancestorCost(repo, 'a');
    expect(chain.found).toEqual(['a', 'b']);
    expect(chain.costUsd).toBeCloseTo(0.3, 10);
  });
});

describe('kalfa status', () => {
  const plan = { version: 1, goal: 'Fix the QUIC findings', tasks: [{ id: 'R1', title: 'Fix stream limits' }] };

  function statusOf(parentRunId?: string): string {
    const record = readStateFile(join(FIXTURES, 'interrupted-run.state.json'))!.record;
    ensureStateDir(repo);
    writeFileSync(
      join(repo, '.kalfa', 'state.json'),
      JSON.stringify({ ...record, ...(parentRunId ? { parentRunId } : {}) }),
      'utf8',
    );
    writeFileSync(join(repo, 'kalfa.plan.json'), JSON.stringify(plan), 'utf8');
    let out = '';
    showStatus({
      cwd: repo,
      planPath: 'kalfa.plan.json',
      json: false,
      isAlive: () => false,
      write: (text) => void (out += text),
    });
    return out;
  }

  it('shows the chain total when the run has a parent', () => {
    ancestor('parent', 10);
    const record = readStateFile(join(FIXTURES, 'interrupted-run.state.json'))!.record;
    const own =
      Object.values(record.tasks).reduce((sum, t) => sum + t.costUsd, 0) +
      (record.replans ?? []).reduce((sum, r) => sum + r.costUsd, 0);
    const out = statusOf('parent');
    expect(out).toContain(`chain total $${(own + 10).toFixed(4)} over 2 run(s), following up parent`);
  });

  it('says which ancestor counted as $0', () => {
    expect(statusOf('gone')).toMatch(/chain total .* over 1 run\(s\), following up gone — no readable state for gone/);
  });

  it('shows no chain line without a parent', () => {
    expect(statusOf()).not.toContain('chain total');
    const record = readStateFile(join(FIXTURES, 'interrupted-run.state.json'))!.record;
    expect(renderStatus(PlanSchema.parse(plan), record, false)).not.toContain('chain total');
  });
});
