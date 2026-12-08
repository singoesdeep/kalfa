import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { ConfigSchema } from '../src/config/schema.js';
import { PlanSchema, type Plan } from '../src/plan/schema.js';
import {
  extractNonGoals,
  replanAgent,
  requestRevision,
  validateRevision,
  type ReplanInput,
} from '../src/plan/replan.js';
import { renderBoard, renderBoardPlain } from '../src/board/board.js';
import { Runner } from '../src/runner/runner.js';
import type { ProviderClock } from '../src/runner/provider-wait.js';
import { StateStore } from '../src/state/store.js';
import { Journal } from '../src/journal/journal.js';
import type { AgentInvoker } from '../src/agents/provider.js';
import type { AgentRun, RunRecord } from '../src/types.js';

/**
 * Replanning after a block, against a real git repository with every agent
 * stubbed — the planner included. Nothing here calls a real CLI.
 */

let repo: string;

const git = (args: string[]): string =>
  execFileSync('git', args, { cwd: repo, encoding: 'utf8' }).trim();

beforeEach(() => {
  repo = mkdtempSync(join(tmpdir(), 'kalfa-replan-'));
  git(['init', '-q']);
  git(['config', 'user.email', 'test@example.com']);
  git(['config', 'user.name', 'Test']);
  git(['config', 'commit.gpgsign', 'false']);
  writeFileSync(join(repo, 'seed.txt'), 'seed\n', 'utf8');
  git(['add', '.']);
  git(['commit', '-q', '-m', 'seed']);
});

afterEach(() => {
  rmSync(repo, { recursive: true, force: true });
});

const ok = (text = 'done'): AgentRun => ({ text, ok: true, costUsd: 0.01, costKnown: true, durationMs: 5 });

const writes = (name: string) => (): AgentRun => {
  writeFileSync(join(repo, name), 'x\n', 'utf8');
  return ok();
};

/** A scripted agent that also remembers what it was asked. */
function scripted(script: Array<() => AgentRun>, label = 'stub') {
  const prompts: string[] = [];
  const agent = {
    label,
    provider: 'claude',
    invoke: async (prompt: string) => {
      prompts.push(prompt);
      const step = script[Math.min(prompts.length - 1, script.length - 1)]!;
      return step();
    },
  } as unknown as AgentInvoker;
  return { agent, prompts };
}

const answer = (payload: unknown) => (): AgentRun => ok(JSON.stringify(payload));

/** Fails while bad.txt exists in the tree. Cross-platform: node is on PATH. */
const NO_BAD = {
  name: 'no-bad',
  run: `node -e "process.exit(require('fs').existsSync('bad.txt') ? 1 : 0)"`,
};

function setup(opts: {
  policy?: Record<string, unknown>;
  tasks: Array<Record<string, unknown>>;
  builder: AgentInvoker;
  planner?: AgentInvoker;
  plan?: Plan;
  signal?: AbortSignal;
  providerClock?: ProviderClock;
}) {
  const config = ConfigSchema.parse({
    agents: { builder: { provider: 'claude' } },
    gates: [NO_BAD],
    policy: { review: false, max_attempts: 1, ...opts.policy },
  });
  const plan = opts.plan ?? PlanSchema.parse({ version: 1, goal: 'test', tasks: opts.tasks });
  if (!existsSync(join(repo, 'kalfa.plan.json'))) {
    writeFileSync(join(repo, 'kalfa.plan.json'), `${JSON.stringify(plan, null, 2)}\n`, 'utf8');
    git(['add', '.']);
    git(['commit', '-q', '-m', 'plan']);
  }
  const store = new StateStore(repo, 'testrun', 'kalfa.plan.json');
  const journal = new Journal(repo, 'testrun');
  const runner = new Runner({
    cwd: repo,
    config,
    plan,
    planPath: 'kalfa.plan.json',
    runId: 'testrun',
    store,
    journal,
    ...(opts.signal ? { signal: opts.signal } : {}),
    ...(opts.providerClock ? { providerClock: opts.providerClock } : {}),
    makeInvoker: () => opts.builder,
    ...(opts.planner ? { makePlanner: () => opts.planner! } : {}),
  });
  return { runner, store, journal };
}

const THREE = [
  { id: 'T1', title: 'base' },
  { id: 'T2', title: 'the impossible one', deps: ['T1'] },
  { id: 'T3', title: 'docs', deps: ['T2'] },
];

/** A valid revision of THREE after T2 blocks. */
const GOOD_REVISION = {
  summary: 'T2 demanded the impossible; rewritten narrower, and docs never needed it.',
  tasks: [
    { id: 'T2b', title: 'the possible one', details: 'narrower', deps: ['T1'] },
    { id: 'T3', title: 'docs', deps: [] },
  ],
  changes: [
    { kind: 'rewrite', task: 'T2', into: ['T2b'], why: 'the acceptance criterion could not be met' },
    { kind: 'remove_dep', task: 'T3', dep: 'T2', why: 'docs do not import T2 code' },
    { kind: 'edit', task: 'T3', why: 'dependency removed' },
  ],
};

const events = (journal: Journal, type: string) => journal.read().filter((e) => e.type === type);

describe('replanning after a block', () => {
  it('rewrites the blocked task, runs it, and runs the dependents instead of skipping them', async () => {
    mkdirSync(join(repo, 'docs'), { recursive: true });
    writeFileSync(
      join(repo, 'docs', 'SPEC.md'),
      '# Spec\n\n## Behaviour\n\nstuff\n\n## Non-goals\n\n- no caching layer\n\n## Later\n\nx\n',
      'utf8',
    );
    const builder = scripted([writes('a.txt'), writes('bad.txt'), writes('b.txt'), writes('c.txt')]);
    const planner = scripted([answer(GOOD_REVISION)], 'planner');
    const { runner, store, journal } = setup({ tasks: THREE, builder: builder.agent, planner: planner.agent });

    const summary = await runner.run();

    expect(summary.counts.done).toBe(3);
    expect(summary.counts.blocked).toBe(1);
    expect(summary.counts.skipped).toBe(0);
    expect(store.task('T2').status).toBe('blocked');
    expect(store.task('T2b').status).toBe('done');
    expect(store.task('T2b').commit).toBeTruthy();
    expect(store.task('T3').status).toBe('done');
    expect(git(['status', '--porcelain'])).toBe('');

    // What the planner was told.
    const prompt = planner.prompts[0]!;
    expect(prompt).toContain('T1: base');
    expect(prompt).toContain(store.task('T1').commit!.slice(0, 8));
    expect(prompt).toContain('"id": "T2"');
    expect(prompt).toContain('GATES: failed');
    expect(prompt).toContain('no caching layer');
    expect(prompt).not.toContain('## Later');

    // The plan file on the run branch is the revision, committed on its own.
    expect(git(['log', '--format=%s'])).toContain('kalfa: replan after T2');
    const committed = JSON.parse(git(['show', 'HEAD:kalfa.plan.json'])) as Plan;
    expect(committed.tasks.map((t) => t.id)).toEqual(['T1', 'T2b', 'T3']);

    // Versioned in the run's state directory, original included.
    const runDir = join(repo, '.kalfa', 'runs', 'testrun');
    expect(existsSync(join(runDir, 'plan.rev-0.json'))).toBe(true);
    expect(existsSync(join(runDir, 'plan.rev-1.json'))).toBe(true);
    expect(readFileSync(join(runDir, 'plan.rev-1.md'), 'utf8')).toContain('docs do not import T2 code');
    expect(store.run.activePlan).toEqual({ path: '.kalfa/runs/testrun/plan.rev-1.json', revision: 1 });

    // Never silent: journal, BLOCKED.md, board.
    const revised = events(journal, 'plan_revised');
    expect(revised).toHaveLength(1);
    expect(revised[0]!['changes']).toHaveLength(3);
    const blocked = readFileSync(join(repo, 'BLOCKED.md'), 'utf8');
    expect(blocked).toContain('Replanned after T2 (revision 1)');
    expect(blocked).toContain('the acceptance criterion could not be met');
    const board = readFileSync(join(repo, 'TASKS.md'), 'utf8');
    expect(board).toContain('## Plan revised');
    expect(board).toContain('docs do not import T2 code');
    expect(board).toMatch(/T2: the impossible one \| blocked, replanned \(rev 1\)/);
  });

  it('feeds validation errors back and falls back to skipping after three invalid revisions', async () => {
    const bad = answer({ tasks: [{ id: 'T2', title: 'same id again' }], changes: [] });
    const builder = scripted([writes('a.txt'), writes('bad.txt')]);
    const planner = scripted([bad, bad, bad, answer(GOOD_REVISION)], 'planner');
    const { runner, store, journal } = setup({ tasks: THREE, builder: builder.agent, planner: planner.agent });

    const summary = await runner.run();

    expect(planner.prompts).toHaveLength(3);
    expect(planner.prompts[1]).toContain('previous revision was rejected');
    expect(planner.prompts[1]).toContain('"T2" is the task that blocked');
    expect(summary.counts.skipped).toBe(1);
    expect(store.task('T3').status).toBe('skipped');

    expect(store.run.replans).toHaveLength(1);
    expect(store.run.replans![0]!.outcome).toBe('failed');
    expect(store.run.replans![0]!.tries).toBe(3);
    expect(store.run.activePlan).toBeUndefined();
    expect(events(journal, 'replan_failed')).toHaveLength(1);
    expect(readFileSync(join(repo, 'BLOCKED.md'), 'utf8')).toContain('Replanning after T2 failed');
    expect(readFileSync(join(repo, 'TASKS.md'), 'utf8')).toContain('Replanning after T2 failed');
    // The plan file is untouched.
    expect(git(['log', '--format=%s']).split('\n')).not.toContain('kalfa: replan after T2');
    expect((JSON.parse(git(['show', 'HEAD:kalfa.plan.json'])) as Plan).tasks.map((t) => t.id)).toEqual([
      'T1',
      'T2',
      'T3',
    ]);
  });

  it.each([
    ['fatal', 'Not logged in'],
    ['transient', 'rate limited'],
  ] as const)('names the planner when its %s provider failure stops the run, through the runner', async (kind, message) => {
    const unavailable = (): AgentRun => ({
      text: '',
      ok: false,
      error: message,
      providerFailure: { kind, message },
      costUsd: 0.01,
      costKnown: true,
      durationMs: 1,
    });
    const builder = scripted([writes('a.txt'), writes('bad.txt')]);
    const planner = scripted([unavailable, answer(GOOD_REVISION)], 'planner');
    const { runner, store, journal } = setup({
      // No wait: a transient failure gives up at once, so no real sleeping.
      policy: { provider_wait_minutes: 0 },
      tasks: THREE,
      builder: builder.agent,
      planner: planner.agent,
    });

    const summary = await runner.run();

    const expected = `planner unavailable: claude: ${message}`;
    expect(planner.prompts).toHaveLength(1);
    // The reported reason names the planner...
    const skipped = events(journal, 'replan_skipped');
    expect(skipped).toHaveLength(1);
    expect(skipped[0]).toMatchObject({ taskId: 'T2', reason: expected });
    expect(readFileSync(join(repo, 'BLOCKED.md'), 'utf8')).toContain(`### Not replanned after T2\n- ${expected}.`);
    // ...while the run still stops resumably, as any provider stop does.
    expect(summary.stoppedEarly).toBe(`provider unavailable: claude: ${message}`);
    expect(events(journal, 'provider_unavailable')).toHaveLength(1);
    expect(events(journal, 'replan_failed')).toHaveLength(0);
    expect(store.run.replans ?? []).toHaveLength(0);
    expect(store.task('T3').status).toBe('pending');
    // Two builder calls and one planner call, counted once each.
    expect(summary.costUsd).toBeCloseTo(0.03);
  });

  it('waits out a transient planner provider failure and replans, through the runner', async () => {
    const limited = (): AgentRun => ({
      text: '',
      ok: false,
      error: 'rate limited',
      providerFailure: { kind: 'transient', message: 'rate limited' },
      costUsd: 0,
      costKnown: true,
      durationMs: 1,
    });
    let now = Date.parse('2026-01-01T00:00:00Z');
    const slept: number[] = [];
    const providerClock: ProviderClock = {
      now: () => now,
      sleep: async (ms) => {
        slept.push(ms);
        now += ms;
      },
    };
    const builder = scripted([writes('a.txt'), writes('bad.txt'), writes('b.txt'), writes('c.txt')]);
    const planner = scripted([limited, answer(GOOD_REVISION)], 'planner');
    const { runner, store, journal } = setup({ tasks: THREE, builder: builder.agent, planner: planner.agent, providerClock });

    const summary = await runner.run();

    expect(planner.prompts).toHaveLength(2);
    expect(slept).toHaveLength(1);
    expect(events(journal, 'provider_wait')).toHaveLength(1);
    expect(events(journal, 'replan_skipped')).toHaveLength(0);
    expect(summary.stoppedEarly).toBeUndefined();
    expect(store.run.replans![0]!.outcome).toBe('revised');
    expect(store.isDone('T2b')).toBe(true);
    expect(store.isDone('T3')).toBe(true);
  });

  it('rejects a revision that changes a done task, and accepts the corrected one', async () => {
    const touchesDone = answer({
      ...GOOD_REVISION,
      tasks: [{ id: 'T1', title: 'base, but different' }, ...GOOD_REVISION.tasks],
    });
    const builder = scripted([writes('a.txt'), writes('bad.txt'), writes('b.txt'), writes('c.txt')]);
    const planner = scripted([touchesDone, answer(GOOD_REVISION)], 'planner');
    const { runner, store } = setup({ tasks: THREE, builder: builder.agent, planner: planner.agent });

    await runner.run();

    expect(planner.prompts).toHaveLength(2);
    expect(planner.prompts[1]).toContain('"T1" is done and cannot be changed');
    expect(store.task('T1').attempts).toHaveLength(1);
    expect(store.task('T2b').status).toBe('done');
  });

  it('honours max_replans: a rewritten task that blocks again is not replanned past the limit', async () => {
    const revision = {
      tasks: [
        { id: 'T1b', title: 'base, retried' },
        { id: 'T2', title: 'next', deps: ['T1b'] },
      ],
      changes: [
        { kind: 'rewrite', task: 'T1', into: ['T1b'], why: 'try it smaller' },
        { kind: 'remove_dep', task: 'T2', dep: 'T1', why: 'now needs the rewrite instead' },
        { kind: 'edit', task: 'T2', why: 'depends on T1b' },
      ],
    };
    const builder = scripted([writes('bad.txt')]);
    const planner = scripted([answer(revision)], 'planner');
    const { runner, store, journal } = setup({
      // Raised, so the run is stopped by max_replans and not by the block limit.
      policy: { max_replans: 1, abort_after_consecutive_blocks: 10 },
      tasks: [{ id: 'T1', title: 'base' }, { id: 'T2', title: 'next', deps: ['T1'] }],
      builder: builder.agent,
      planner: planner.agent,
    });

    const summary = await runner.run();

    expect(planner.prompts).toHaveLength(1);
    expect(store.task('T1').status).toBe('blocked');
    expect(store.task('T1b').status).toBe('blocked');
    expect(store.task('T2').status).toBe('skipped');
    expect(summary.counts.blocked).toBe(2);
    const skipped = events(journal, 'replan_skipped');
    expect(skipped).toHaveLength(1);
    expect(String(skipped[0]!['reason'])).toContain('max_replans');
    expect(readFileSync(join(repo, 'BLOCKED.md'), 'utf8')).toContain('Not replanned after T1b');
  });

  it('does not reset the consecutive-block count: a replanned task blocking again counts', async () => {
    const revision = {
      tasks: [{ id: 'T1b', title: 'base, retried' }],
      changes: [{ kind: 'rewrite', task: 'T1', into: ['T1b'], why: 'try it smaller' }],
    };
    const builder = scripted([writes('bad.txt')]);
    const planner = scripted([answer(revision)], 'planner');
    const { runner } = setup({
      policy: { abort_after_consecutive_blocks: 2 },
      tasks: [{ id: 'T1', title: 'base' }],
      builder: builder.agent,
      planner: planner.agent,
    });

    const summary = await runner.run();
    expect(summary.stoppedEarly).toContain('2 consecutive tasks blocked');
  });

  it('skips replanning once the cost ceiling is reached', async () => {
    const builder = scripted([writes('bad.txt')]);
    const planner = scripted([answer(GOOD_REVISION)], 'planner');
    const { runner, journal } = setup({
      policy: { max_run_cost_usd: 0.005 },
      tasks: THREE,
      builder: builder.agent,
      planner: planner.agent,
    });

    await runner.run();

    expect(planner.prompts).toHaveLength(0);
    expect(String(events(journal, 'replan_skipped')[0]!['reason'])).toContain('cost ceiling');
  });

  it('does nothing new when replanning is turned off', async () => {
    const builder = scripted([writes('a.txt'), writes('bad.txt')]);
    const planner = scripted([answer(GOOD_REVISION)], 'planner');
    const { runner, store } = setup({
      policy: { replan: false },
      tasks: THREE,
      builder: builder.agent,
      planner: planner.agent,
    });

    await runner.run();
    expect(planner.prompts).toHaveLength(0);
    expect(store.task('T3').status).toBe('skipped');
    expect(store.run.replans ?? []).toHaveLength(0);
  });

  it('replans with commit_per_task off, where the board is legitimately uncommitted', async () => {
    const builder = scripted([writes('a.txt'), writes('bad.txt'), writes('b.txt'), writes('c.txt')]);
    const planner = scripted([answer(GOOD_REVISION)], 'planner');
    const { runner, store } = setup({
      policy: { commit_per_task: false },
      tasks: THREE,
      builder: builder.agent,
      planner: planner.agent,
    });

    await runner.run();

    expect(store.run.replans![0]!.outcome).toBe('revised');
    expect(store.task('T3').status).toBe('done');
    expect(existsSync(join(repo, 'TASKS.md'))).toBe(true);
    expect(git(['stash', 'list'])).not.toContain('replan');
  });

  it('fails the replan, and says why, when the planner writes to the repository', async () => {
    const builder = scripted([writes('a.txt'), writes('bad.txt')]);
    const planner = scripted([
      () => {
        writeFileSync(join(repo, 'sneaky.txt'), 'x\n', 'utf8');
        return answer(GOOD_REVISION)();
      },
    ]);
    const { runner, store } = setup({ tasks: THREE, builder: builder.agent, planner: planner.agent });

    await runner.run();

    expect(store.run.replans![0]!.outcome).toBe('failed');
    expect(store.run.replans![0]!.error).toContain('changed the repository');
    expect(store.task('T3').status).toBe('skipped');
    expect(git(['ls-files'])).not.toContain('sneaky.txt');
  });

  it('fails the replan when the planner swaps two status lines for one path that spells both', async () => {
    // A path with a line break in it, committed and marked skip-worktree so it
    // never needs to exist on disk (Windows refuses such a file name).
    // protectNTFS off is what lets a Windows git hold it in the index at all.
    git(['config', 'core.protectNTFS', 'false']);
    writeFileSync(join(repo, 'one'), 'one\n', 'utf8');
    writeFileSync(join(repo, 'two'), 'two\n', 'utf8');
    git(['add', 'one', 'two']);
    // Content no other file has, so git never pairs its deletion as a rename.
    const blob = execFileSync('git', ['hash-object', '-w', '--stdin'], {
      cwd: repo,
      input: 'a path with a line break\n',
      encoding: 'utf8',
    }).trim();
    const tricky = 'one\nD  two';
    git(['update-index', '--add', '--cacheinfo', `100644,${blob},${tricky}`]);
    git(['commit', '-q', '-m', 'tricky path']);
    git(['update-index', '--skip-worktree', tricky]);

    // T2 deletes `one` and `two`, then blocks. With commit_per_task and the
    // stash off its work stays staged: `D  one` and `D  two`.
    const builder = scripted([
      writes('a.txt'),
      () => {
        rmSync(join(repo, 'one'));
        rmSync(join(repo, 'two'));
        return writes('bad.txt')();
      },
    ]);
    // The planner puts `one` and `two` back and stages the deletion of the
    // one path whose status line, `D  one\nD  two`, reads character for
    // character as the two lines it removed.
    const planner = scripted([
      () => {
        const status = execFileSync('git', ['status', '--porcelain', '-z'], { cwd: repo, encoding: 'utf8' });
        expect(status.split('\0')).toEqual(expect.arrayContaining(['D  one', 'D  two']));
        git(['reset', '-q', 'HEAD', '--', 'one', 'two']);
        git(['checkout', 'HEAD', '--', 'one', 'two']);
        git(['update-index', '--force-remove', tricky]);
        return answer(GOOD_REVISION)();
      },
    ]);
    const { runner, store } = setup({
      policy: { commit_per_task: false, stash_failed_work: false },
      tasks: THREE,
      builder: builder.agent,
      planner: planner.agent,
    });

    await runner.run();

    expect(planner.prompts).toHaveLength(1);
    expect(store.run.replans![0]!.outcome).toBe('failed');
    expect(store.run.replans![0]!.error).toContain('changed the repository');
    expect(store.task('T3').status).toBe('skipped');
  });

  it('counts planner spend in the run total', async () => {
    const builder = scripted([writes('a.txt'), writes('bad.txt'), writes('b.txt'), writes('c.txt')]);
    const planner = scripted([answer(GOOD_REVISION)], 'planner');
    const { runner, store } = setup({ tasks: THREE, builder: builder.agent, planner: planner.agent });

    const summary = await runner.run();
    // Four builder calls and one planner call, at a cent each.
    expect(summary.costUsd).toBeCloseTo(0.05);
    expect(store.run.replans![0]!.costUsd).toBeCloseTo(0.01);
  });
});

describe('resuming a replanned run', () => {
  it('loads the revised plan from state rather than the plan it was started with', async () => {
    const original = PlanSchema.parse({ version: 1, goal: 'test', tasks: THREE });
    const controller = new AbortController();

    // First invocation: T1 lands, T2 blocks, the planner revises — and the
    // operator presses Ctrl-C while it does.
    const first = scripted([writes('a.txt'), writes('bad.txt')]);
    const planner = scripted([
      () => {
        controller.abort();
        return answer(GOOD_REVISION)();
      },
    ]);
    const one = setup({ tasks: THREE, builder: first.agent, planner: planner.agent, signal: controller.signal });
    const stopped = await one.runner.run();
    expect(stopped.stoppedEarly).toBe('aborted by user');
    expect(one.store.run.tasks['T2b']).toBeUndefined();

    // Second invocation, same run id, handed the ORIGINAL plan as main.ts
    // would if the plan file had been put back.
    const second = scripted([writes('b.txt'), writes('c.txt')]);
    const two = setup({ tasks: THREE, plan: original, builder: second.agent });
    const summary = await two.runner.run();

    expect(second.prompts).toHaveLength(2);
    expect(second.prompts[0]).toContain('T2b');
    expect(two.store.task('T2').status).toBe('blocked');
    expect(two.store.task('T2').attempts).toHaveLength(1);
    expect(two.store.task('T2b').status).toBe('done');
    expect(two.store.task('T3').status).toBe('done');
    expect(summary.counts.done).toBe(3);
    expect(events(two.journal, 'plan_resumed')).toHaveLength(1);
  });

  it('refuses to resume when the active revision is missing, rather than run the original', async () => {
    const builder = scripted([writes('a.txt'), writes('bad.txt'), writes('b.txt'), writes('c.txt')]);
    const planner = scripted([answer(GOOD_REVISION)], 'planner');
    const one = setup({ tasks: THREE, builder: builder.agent, planner: planner.agent });
    await one.runner.run();

    rmSync(join(repo, '.kalfa', 'runs', 'testrun', 'plan.rev-1.json'));
    const two = setup({ tasks: THREE, builder: builder.agent });
    await expect(two.runner.run()).rejects.toThrow(/active plan .* is missing/);
  });
});

describe('requesting a revision from an unavailable planner', () => {
  const plan = PlanSchema.parse({ version: 1, goal: 'g', tasks: [{ id: 'T1', title: 'one' }] });
  const input: ReplanInput = {
    plan,
    trigger: plan.tasks[0]!,
    reason: 'no attempt passed',
    done: [],
    settled: [],
    usedIds: ['T1'],
  };

  it('stops at the first provider failure and names the provider, not the revision', async () => {
    const failed = (): AgentRun => ({
      text: '',
      ok: false,
      error: 'Not logged in',
      providerFailure: { kind: 'fatal', message: 'Not logged in' },
      costUsd: 0,
      costKnown: true,
      durationMs: 1,
    });
    const { agent, prompts } = scripted([failed, answer(GOOD_REVISION)], 'planner');

    const result = await requestRevision(agent, input, { cwd: repo, maxTries: 3 });

    expect(result.revision).toBeUndefined();
    expect(result.error).toBe('planner unavailable: claude: Not logged in');
    expect(result.error!.startsWith('planner unavailable: ')).toBe(true);
    expect(result.error).not.toContain('did not produce a valid revision');
    expect(result.tries).toBe(1);
    expect(prompts).toHaveLength(1);
  });

  it('still repairs a failed run that is not a provider failure', async () => {
    const failed = (): AgentRun => ({ text: '', ok: false, error: 'exit 1', costUsd: 0, costKnown: true, durationMs: 1 });
    const { agent, prompts } = scripted([failed], 'planner');

    const result = await requestRevision(agent, input, { cwd: repo, maxTries: 2 });

    expect(result.error).toContain('did not produce a valid revision in 2 tries');
    expect(prompts).toHaveLength(2);
  });
});

describe('validating a revision', () => {
  const plan = PlanSchema.parse({
    version: 1,
    goal: 'g',
    tasks: [
      { id: 'T1', title: 'one' },
      { id: 'T2', title: 'two', deps: ['T1'], gates: ['typecheck'] },
      { id: 'T3', title: 'three', deps: ['T2'] },
      { id: 'T4', title: 'four', deps: ['T1'] },
    ],
  });
  const input: ReplanInput = {
    plan,
    trigger: plan.tasks[1]!,
    reason: 'no attempt passed',
    done: [{ id: 'T1', title: 'one', commit: 'abc12345' }],
    settled: [],
    usedIds: ['T1', 'T2', 'OLD'],
  };
  const keepRest = [
    { id: 'T3', title: 'three', deps: [] },
    { id: 'T4', title: 'four', deps: ['T1'] },
  ];
  const errorsOf = (raw: unknown): string => {
    const result = validateRevision(input, raw);
    return result.ok ? '' : result.errors;
  };

  it('accepts a drop with its reason and returns the assembled plan', () => {
    const result = validateRevision(input, {
      tasks: keepRest,
      changes: [
        { kind: 'drop', task: 'T2', why: 'not needed' },
        { kind: 'remove_dep', task: 'T3', dep: 'T2', why: 'never real' },
      ],
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.revision.plan.tasks.map((t) => t.id)).toEqual(['T1', 'T3', 'T4']);
    expect(result.revision.retired).toEqual([{ id: 'T2', title: 'two' }]);
  });

  it('rejects a change the planner did not declare', () => {
    const errors = errorsOf({
      tasks: [{ id: 'T3', title: 'three', deps: [] }, { id: 'T4', title: 'four, renamed', deps: ['T1'] }],
      changes: [
        { kind: 'drop', task: 'T2', why: 'x' },
        { kind: 'remove_dep', task: 'T3', dep: 'T2', why: 'x' },
      ],
    });
    expect(errors).toContain('"T4" was changed but no change says why');
  });

  it('rejects a removed dependency that is not declared as remove_dep', () => {
    const errors = errorsOf({
      tasks: keepRest,
      changes: [
        { kind: 'drop', task: 'T2', why: 'x' },
        { kind: 'edit', task: 'T3', why: 'x' },
      ],
    });
    expect(errors).toContain('"T3" no longer depends on "T2"');
  });

  it('rejects depending on the blocked task', () => {
    const errors = errorsOf({
      tasks: [{ id: 'T2b', title: 'two again', deps: ['T1'], gates: ['typecheck'] }, { id: 'T3', title: 'three', deps: ['T2'] }, keepRest[1]],
      changes: [{ kind: 'rewrite', task: 'T2', into: ['T2b'], why: 'x' }],
    });
    expect(errors).toContain('depends on "T2", which blocked');
  });

  it('rejects a change without a why', () => {
    expect(errorsOf({ tasks: keepRest, changes: [{ kind: 'drop', task: 'T2', why: '   ' }] })).toContain(
      'one-line `why`',
    );
  });

  it('rejects changing the checks on the work', () => {
    const errors = errorsOf({
      tasks: [{ id: 'T2b', title: 'two, ungated', deps: ['T1'], gates: [] }, ...keepRest],
      changes: [
        { kind: 'rewrite', task: 'T2', into: ['T2b'], why: 'x' },
        { kind: 'remove_dep', task: 'T3', dep: 'T2', why: 'x' },
      ],
    });
    expect(errors).toContain('changes `gates` or `review`');
  });

  it('rejects reusing an id the run already used', () => {
    const errors = errorsOf({
      tasks: [{ id: 'OLD', title: 'two again', deps: ['T1'], gates: ['typecheck'] }, ...keepRest],
      changes: [
        { kind: 'rewrite', task: 'T2', into: ['OLD'], why: 'x' },
        { kind: 'remove_dep', task: 'T3', dep: 'T2', why: 'x' },
      ],
    });
    expect(errors).toContain('"OLD" was already used');
  });

  it('rejects a change aimed at a done task', () => {
    const errors = errorsOf({
      tasks: keepRest,
      changes: [
        { kind: 'drop', task: 'T2', why: 'x' },
        { kind: 'remove_dep', task: 'T3', dep: 'T2', why: 'x' },
        { kind: 'edit', task: 'T1', why: 'x' },
      ],
    });
    expect(errors).toContain('changes: "T1" is done');
  });
});

describe('the replanner agent', () => {
  it('is read-only whatever the override says', () => {
    const config = ConfigSchema.parse({
      agents: {
        builder: { provider: 'codex', model: 'gpt-x' },
        planner: { provider: 'claude', disallowed_tools: ['Bash'] },
      },
      policy: { review: false },
    });
    const agent = replanAgent(config);
    expect(agent.disallowed_tools).toEqual(expect.arrayContaining(['Bash', 'Edit', 'Write']));

    const codex = replanAgent(
      ConfigSchema.parse({
        agents: { builder: { provider: 'claude' }, planner: { provider: 'codex', sandbox: 'workspace-write' } },
        policy: { review: false },
      }),
    );
    expect(codex.sandbox).toBe('read-only');
  });

  it('does not hand a codex model id to the claude planner', () => {
    const config = ConfigSchema.parse({
      agents: { builder: { provider: 'codex', model: 'gpt-x' } },
      policy: { review: false },
    });
    expect(replanAgent(config).model).toBeUndefined();
    expect(replanAgent(config).provider).toBe('claude');
  });

  it('extracts only the non-goals section of a spec', () => {
    const spec = '# S\n\n## Non-goals\n\n- a\n\n### sub\n\n- b\n\n## Next\n\nc';
    expect(extractNonGoals(spec)).toBe('## Non-goals\n\n- a\n\n### sub\n\n- b');
    expect(extractNonGoals('# S\n\nnothing')).toBeUndefined();
  });
});

describe('the board after a replan', () => {
  it('shows the revision, its reasons, and the retired task', () => {
    const plan = PlanSchema.parse({
      version: 1,
      goal: 'g',
      tasks: [{ id: 'T1', title: 'one' }, { id: 'T1b', title: 'one, smaller' }],
    });
    const run: RunRecord = {
      schemaVersion: 2,
      runId: 'r',
      startedAt: 'now',
      planPath: 'kalfa.plan.json',
      activePlan: { path: '.kalfa/runs/r/plan.rev-1.json', revision: 1 },
      tasks: {
        T1: { id: 'T1', status: 'blocked', attempts: [], reason: 'nope', costUsd: 0.1, durationMs: 1 },
      },
      replans: [
        {
          revision: 1,
          at: 'now',
          trigger: { id: 'T1', title: 'one' },
          outcome: 'revised',
          summary: 'made it smaller',
          changes: [{ kind: 'rewrite', task: 'T1', into: ['T1b'], why: 'too big' }],
          retired: [{ id: 'T1', title: 'one' }],
          planFile: '.kalfa/runs/r/plan.rev-1.json',
          tries: 1,
          costUsd: 0.2,
        },
      ],
    };
    // The revised plan no longer names T1; the board still has to.
    const board = renderBoard({ ...plan, tasks: [plan.tasks[1]!] }, run);
    expect(board).toContain('## Plan revised');
    expect(board).toContain('**rewrite** T1 -> T1b — too big');
    expect(board).toContain('T1: one | blocked, replanned (rev 1)');
    expect(board).toContain('### T1: one'); // still under Needs you
    expect(board).toContain('$0.3000');
    expect(board).toContain('a resume follows');

    const plain = renderBoardPlain({ ...plan, tasks: [plan.tasks[1]!] }, run);
    expect(plain).toMatch(/\[!\] T1 .*\[replanned, rev 1\]/);
    expect(plain).toContain('plan revised 1 time(s)');
  });
});

describe('replanning inside a worktree', () => {
  it('writes the revised plan on the run branch, and the revision into the main checkout state', async () => {
    const plan = PlanSchema.parse({ version: 1, goal: 'test', tasks: THREE });
    writeFileSync(join(repo, 'kalfa.plan.json'), `${JSON.stringify(plan, null, 2)}\n`, 'utf8');
    git(['add', '.']);
    git(['commit', '-q', '-m', 'plan']);
    const userPlanBefore = readFileSync(join(repo, 'kalfa.plan.json'), 'utf8');

    const wt = mkdtempSync(join(tmpdir(), 'kalfa-replan-wt-'));
    rmSync(wt, { recursive: true, force: true });
    git(['worktree', 'add', '-q', '-b', 'kalfa/testrun', wt]);

    const inWt = (name: string) => (): AgentRun => {
      writeFileSync(join(wt, name), 'x\n', 'utf8');
      return ok();
    };
    const builder = scripted([inWt('t1.txt'), inWt('bad.txt'), inWt('t2b.txt'), inWt('t3.txt')]);
    const planner = scripted([answer(GOOD_REVISION)]);

    const config = ConfigSchema.parse({
      agents: { builder: { provider: 'claude' } },
      gates: [NO_BAD],
      policy: { review: false, max_attempts: 1 },
    });
    const store = new StateStore(repo, 'testrun', 'kalfa.plan.json');
    const journal = new Journal(repo, 'testrun');
    const runner = new Runner({
      cwd: repo,
      workDir: wt,
      config,
      plan,
      planPath: join(repo, 'kalfa.plan.json'),
      runId: 'testrun',
      store,
      journal,
      makeInvoker: () => builder.agent,
      makePlanner: () => planner.agent,
    });

    try {
      await runner.run();

      // The user's checkout is untouched...
      expect(readFileSync(join(repo, 'kalfa.plan.json'), 'utf8')).toBe(userPlanBefore);
      expect(existsSync(join(repo, 'BLOCKED.md'))).toBe(false);
      // ...the run branch carries the revised plan and the block report...
      const onBranch = JSON.parse(readFileSync(join(wt, 'kalfa.plan.json'), 'utf8')) as Plan;
      expect(onBranch.tasks.map((t) => t.id)).toContain('T2b');
      expect(readFileSync(join(wt, 'BLOCKED.md'), 'utf8')).toMatch(/Replanned after T2/);
      // ...and the revision is run state, in the main checkout.
      const active = store.run.activePlan!;
      expect(existsSync(join(repo, active.path))).toBe(true);
      expect(store.isDone('T2b')).toBe(true);
      expect(store.isDone('T3')).toBe(true);
    } finally {
      execFileSync('git', ['worktree', 'remove', '--force', wt], { cwd: repo });
    }
  });
});
