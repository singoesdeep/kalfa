import { execFileSync } from 'node:child_process';
import { existsSync, linkSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { AgentInvoker, InvokeOptions } from '../src/agents/provider.js';
import { runAutopilot, type AutopilotOptions } from '../src/auto/index.js';
import { readChains } from '../src/auto/state.js';
import { ConfigSchema, type KalfaConfig } from '../src/config/schema.js';
import { collectGarbage } from '../src/gc/gc.js';
import { runQueue, type QueueOptions } from '../src/queue/engine.js';
import type { GoalPlanOutcome, PlanGoalOptions } from '../src/queue/plan-goal.js';
import { readQueues, saveQueueState } from '../src/queue/state.js';
import { Runner, type RunnerOptions } from '../src/runner/runner.js';
import type { AgentRun } from '../src/types.js';

let root: string;
let cwd: string;
let head: string;
let branch: string;
let queueBytes: Buffer;

const git = (...args: string[]): string => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
const isAncestor = (ancestor: string, descendant: string): boolean => {
  try {
    git('merge-base', '--is-ancestor', ancestor, descendant);
    return true;
  } catch {
    return false;
  }
};

const config: KalfaConfig = ConfigSchema.parse({
  agents: { builder: { provider: 'claude' }, reviewer: { provider: 'claude' } },
  isolation: { mode: 'worktree' },
  policy: { review: true, blocking_severity: 'blocker' },
});

const agentResult = (text: string, costUsd = 0.01): AgentRun => ({
  text, costUsd, ok: true, costKnown: true, durationMs: 1, toolEventsSupported: false,
});

function stub(invoke: (prompt: string, opts: InvokeOptions) => AgentRun): AgentInvoker {
  return { provider: 'claude', label: 'stub', invoke: async (prompt: string, opts: InvokeOptions) => invoke(prompt, opts) } as AgentInvoker;
}

let built = 0;
/** Called by the stub builder before each build, so a test can interrupt mid-chain. */
let beforeBuild: () => void = () => undefined;
/** A real autopilot chain whose builder writes one file and whose reviewer finds nothing, so it converges at round 0. */
const chains: AutopilotOptions[] = [];
const runChain: typeof runAutopilot = (opts) => {
  chains.push(opts);
  return runAutopilot({
    ...opts, write: () => undefined,
    run: async (run: RunnerOptions) => new Runner({
      ...run,
      makeInvoker: (role) => role === 'reviewer'
        ? stub(() => agentResult(JSON.stringify({ findings: [] }), 0))
        : stub((_prompt, invocation) => {
          beforeBuild();
          writeFileSync(join(invocation.cwd, `built-${++built}.txt`), `${run.plan.goal}\n`);
          return agentResult('done');
        }),
    }).run(),
  });
};

/** Where each goal was planned: the commit its planning worktree had checked out. */
let plannedOn: Record<string, string>;
const planned = (opts: PlanGoalOptions): GoalPlanOutcome => ({
  kind: 'planned', costUsd: 0.5, attempts: 1,
  plan: { version: 1, goal: opts.goal.goal, tasks: [{ id: 'T1', title: `Build ${opts.goal.id}` }] } as never,
});
function planner(outcomes: Record<string, (opts: PlanGoalOptions) => GoalPlanOutcome> = {}) {
  return async (opts: PlanGoalOptions): Promise<GoalPlanOutcome> => {
    plannedOn[opts.goal.id] = execFileSync('git', ['rev-parse', 'HEAD'], { cwd: opts.cwd, encoding: 'utf8' }).trim();
    return (outcomes[opts.goal.id] ?? planned)(opts);
  };
}

let output: string;
const queue = (overrides: Partial<QueueOptions> = {}) => runQueue({
  cwd, config, runChain, planGoal: planner(), write: (text) => { output += text; }, ...overrides,
});
const state = () => readQueues(cwd)[0]!;
const goal = (id: string) => state().goals.find((candidate) => candidate.id === id)!;
const chainOf = (id: string) => readChains(cwd).find((chain) => chain.chainId === goal(id).chainId)!;

beforeEach(() => {
  built = 0;
  beforeBuild = () => undefined;
  chains.length = 0;
  plannedOn = {};
  output = '';
  root = mkdtempSync(join(tmpdir(), 'kalfa-queue-engine-'));
  cwd = join(root, 'repo');
  mkdirSync(cwd);
  git('init', '-q');
  git('config', 'user.email', 'test@example.com');
  git('config', 'user.name', 'Test');
  git('config', 'commit.gpgsign', 'false');
  git('config', 'core.autocrlf', 'false');
  writeFileSync(join(cwd, 'seed.txt'), 'seed\n');
  writeFileSync(join(cwd, 'kalfa.queue.json'), `${JSON.stringify({
    version: 1,
    goals: [
      { id: 'G1', goal: 'Add the first feature', status: 'pending' },
      { id: 'G2', goal: 'Add the second feature', status: 'pending' },
    ],
  }, null, 2)}\n`);
  git('add', '.');
  git('commit', '-qm', 'seed');
  head = git('rev-parse', 'HEAD');
  branch = git('branch', '--show-current');
  queueBytes = readFileSync(join(cwd, 'kalfa.queue.json'));
});

afterEach(() => rmSync(root, { recursive: true, force: true }));

function expectCheckoutUntouched(): void {
  expect(git('rev-parse', 'HEAD')).toBe(head);
  expect(git('branch', '--show-current')).toBe(branch);
  expect(readFileSync(join(cwd, 'kalfa.queue.json')).equals(queueBytes)).toBe(true);
  expect(git('status', '--porcelain')).toBe('');
}

describe('kalfa auto --queue', () => {
  it('runs two goals in order, stacked, and leaves the checkout untouched', async () => {
    const result = await queue();

    expect(result).toMatchObject({ reason: 'no_pending', resumable: false });
    expect(output).toContain('queue: no pending goals');
    // There is no kalfa.yaml in the checkout, so the per-goal reload keeps the configuration it started with.
    expect(output).toContain('kalfa.yaml no longer loads: ');
    expect(output).toContain('; keeping the configuration the chain started with');
    const saved = state();
    expect(saved).toMatchObject({ endReason: 'no_pending', baseSha: head, baseBranch: branch });
    expect(saved.current).toBeUndefined();
    expect(saved.goals.map((g) => [g.id, g.status, g.endReason])).toEqual([['G1', 'done', 'converged'], ['G2', 'done', 'converged']]);
    const [g1, g2] = [goal('G1'), goal('G2')];
    expect(g1.finalBranch).toBeTruthy();
    expect(g2.finalBranch).toBeTruthy();
    expect(saved.finalBranch).toBe(g2.finalBranch);

    // The first goal builds on HEAD; the second is planned on, and its plan
    // commit descends from, the first goal's final branch.
    expect(plannedOn.G1).toBe(head);
    const g1Plan = chainOf('G1').baseCommit;
    const g2Plan = chainOf('G2').baseCommit;
    expect(git('rev-parse', `${g1Plan}^`)).toBe(head);
    expect(plannedOn.G2).toBe(git('rev-parse', g1.finalBranch!));
    expect(isAncestor(g1.finalBranch!, g2Plan)).toBe(true);
    expect(isAncestor(g2Plan, g2.finalBranch!)).toBe(true);
    expect(chains.map((chain) => chain.startPoint)).toEqual([
      { sha: g1Plan, baseBranch: branch },
      { sha: g2Plan, baseBranch: g1.finalBranch },
    ]);

    // Costs: planning (0.5 each) plus each chain's own.
    expect(g1.costUsd).toBeCloseTo(0.5 + chainOf('G1').runs[0]!.costUsd);
    expect(saved.costUsd).toBeCloseTo(g1.costUsd! + g2.costUsd!);

    // The planning worktrees are gone, and the user's checkout never moved.
    for (const id of ['G1', 'G2']) {
      expect(existsSync(join(root, '.kalfa-worktrees', 'repo', `${saved.queueId}-${id}-plan`))).toBe(false);
    }
    expectCheckoutUntouched();
  }, 120_000);

  it('commits exactly the plan and the queue copy as "kalfa: plan goal <id>"', async () => {
    await queue({ maxGoals: 1 });
    const commit = chainOf('G1').baseCommit;
    expect(git('show', '-s', '--format=%s', commit)).toBe('kalfa: plan goal G1');
    expect(git('show', '--name-only', '--format=', commit).split('\n').sort()).toEqual(['kalfa.plan.json', 'kalfa.queue.json']);
    const committed = JSON.parse(git('show', `${commit}:kalfa.queue.json`)) as { goals: { id: string; status: string }[] };
    expect(committed.goals.map((g) => [g.id, g.status])).toEqual([['G1', 'running'], ['G2', 'pending']]);
    expect(JSON.parse(git('show', `${commit}:kalfa.plan.json`))).toMatchObject({ goal: 'Add the first feature' });
  }, 120_000);

  it('fails a goal whose plan is invalid and runs the next one', async () => {
    const result = await queue({
      planGoal: planner({ G1: () => ({ kind: 'invalid', reason: 'the plan did not validate', costUsd: 0.25 }) }),
    });

    expect(result.reason).toBe('no_pending');
    expect(goal('G1')).toMatchObject({ status: 'failed', reason: 'the plan did not validate', costUsd: 0.25 });
    expect(goal('G1').finishedAt).toBeTruthy();
    expect(goal('G1').chainId).toBeUndefined();
    expect(goal('G2')).toMatchObject({ status: 'done', endReason: 'converged' });
    // With nothing to stack on, the second goal builds on HEAD.
    expect(plannedOn.G2).toBe(head);
    expect(chains).toHaveLength(1);
    expect(existsSync(join(root, '.kalfa-worktrees', 'repo', `${state().queueId}-G1-plan`))).toBe(false);
    expectCheckoutUntouched();
  }, 120_000);

  it('fails a goal whose planner committed in the planning worktree, and runs the next one', async () => {
    const result = await queue({
      planGoal: planner({
        G1: (opts) => {
          const inTree = (...args: string[]): string => execFileSync('git', args, { cwd: opts.cwd, encoding: 'utf8' });
          writeFileSync(join(opts.cwd, 'stray.txt'), 'not part of any plan\n');
          inTree('add', 'stray.txt');
          inTree('-c', 'user.email=test@example.com', '-c', 'user.name=Test', '-c', 'commit.gpgsign=false',
            'commit', '-qm', 'planner commit');
          return planned(opts);
        },
      }),
    });

    expect(result.reason).toBe('no_pending');
    expect(goal('G1')).toMatchObject({ status: 'failed' });
    expect(goal('G1').reason).toMatch(/^the planner moved HEAD of the planning worktree from /);
    expect(goal('G1').chainId).toBeUndefined();
    // No chain ran for G1, and G2 stacks on HEAD without the planner's commit.
    expect(chains).toHaveLength(1);
    expect(goal('G2')).toMatchObject({ status: 'done', endReason: 'converged' });
    expect(plannedOn.G2).toBe(head);
    expect(git('rev-parse', `${chainOf('G2').baseCommit}^`)).toBe(head);
    expect(existsSync(join(root, '.kalfa-worktrees', 'repo', `${state().queueId}-G1-plan`))).toBe(false);
    expectCheckoutUntouched();
  }, 120_000);

  it('fails a goal whose planner switched the planning worktree to a branch at the base commit, leaving the branch alone', async () => {
    git('branch', 'user-work', head);
    const result = await queue({
      planGoal: planner({
        G1: (opts) => {
          execFileSync('git', ['switch', '-q', 'user-work'], { cwd: opts.cwd });
          return planned(opts);
        },
      }),
    });

    expect(git('rev-parse', 'user-work')).toBe(head);
    expect(result.reason).toBe('no_pending');
    expect(goal('G1')).toMatchObject({ status: 'failed' });
    expect(goal('G1').reason).toMatch(/^the planner checked out user-work in the planning worktree/);
    expect(goal('G1').chainId).toBeUndefined();
    expect(chains).toHaveLength(1);
    expect(goal('G2')).toMatchObject({ status: 'done', endReason: 'converged' });
    expect(plannedOn.G2).toBe(head);
    expect(existsSync(join(root, '.kalfa-worktrees', 'repo', `${state().queueId}-G1-plan`))).toBe(false);
    expectCheckoutUntouched();
  }, 120_000);

  it('saves the chain id it finds by plan commit before resuming that chain', async () => {
    const controller = new AbortController();
    beforeBuild = () => controller.abort();
    await queue({ signal: controller.signal });
    // A crash between the chain's creation and the save of its auto_start left no chain id behind.
    const crashed = state();
    const chainId = crashed.current!.chainId!;
    expect(readChains(cwd).find((chain) => chain.chainId === chainId)?.baseCommit).toBe(crashed.current!.planCommit);
    delete crashed.current!.chainId;
    delete crashed.goals.find((candidate) => candidate.id === 'G1')!.chainId;
    saveQueueState(cwd, crashed);

    beforeBuild = () => undefined;
    const onDisk: { current?: string; goal?: string }[] = [];
    const resumed = await queue({
      resume: true,
      runChain: (opts) => {
        // What chain-end gc would read from disk while this chain runs.
        if (opts.resume) onDisk.push({ current: state().current?.chainId, goal: goal('G1').chainId });
        return runChain(opts);
      },
    });

    expect(resumed.reason).toBe('no_pending');
    // The resumed chain emits no auto_start; the id must already be on disk when it starts.
    expect(onDisk).toEqual([{ current: chainId, goal: chainId }]);
    expect(goal('G1')).toMatchObject({ status: 'done', chainId });
  }, 120_000);

  it('stops resumably on a fatal planner failure, and --resume finishes the queue', async () => {
    const stopped = await queue({
      planGoal: planner({
        G1: () => ({ kind: 'unavailable', fatal: true, reason: 'planner unavailable: claude: logged out', costUsd: 0 }),
      }),
    });

    expect(stopped).toMatchObject({ reason: 'provider_unavailable', resumable: true });
    const first = state();
    expect(first.endReason).toBeUndefined();
    expect(first.lastStop).toEqual({ reason: 'provider_unavailable', detail: 'planner unavailable: claude: logged out' });
    expect(first.current).toBeUndefined();
    expect(goal('G1').status).toBe('pending');
    expect(goal('G1').startedAt).toBeUndefined();
    expect(goal('G2').status).toBe('pending');
    expect(chains).toHaveLength(0);
    await expect(queue()).rejects.toThrow(`queue ${first.queueId} is unfinished`);

    const resumed = await queue({ resume: true });

    expect(resumed).toMatchObject({ queueId: first.queueId, reason: 'no_pending' });
    expect(readQueues(cwd)).toHaveLength(1);
    expect(state().lastStop).toBeUndefined();
    expect(state().goals.map((g) => g.status)).toEqual(['done', 'done']);
    expect(isAncestor(goal('G1').finalBranch!, chainOf('G2').baseCommit)).toBe(true);
    expectCheckoutUntouched();
  }, 120_000);

  it('refuses a planning path it does not own and never deletes what is there', async () => {
    await queue({
      planGoal: planner({ G1: () => ({ kind: 'unavailable', fatal: true, reason: 'logged out', costUsd: 0 }) }),
    });
    // Something that is not a worktree of this repo sits where G1 would be planned.
    const occupied = join(root, '.kalfa-worktrees', 'repo', `${state().queueId}-G1-plan`);
    mkdirSync(join(occupied, 'keep'), { recursive: true });
    writeFileSync(join(occupied, 'keep', 'notes.txt'), 'mine\n');

    await expect(queue({ resume: true })).rejects.toThrow('refusing to create the planning worktree');

    expect(readFileSync(join(occupied, 'keep', 'notes.txt'), 'utf8')).toBe('mine\n');
    expect(chains).toHaveLength(0);
    expect(state().endReason).toBeUndefined();
    expectCheckoutUntouched();

    // Once the path is free, the queue resumes normally.
    rmSync(occupied, { recursive: true, force: true });
    const resumed = await queue({ resume: true });
    expect(resumed.reason).toBe('no_pending');
    expect(state().goals.map((g) => g.status)).toEqual(['done', 'done']);
  }, 120_000);

  it('never writes the plan through a link the planner left in the planning worktree', async () => {
    const target = join(cwd, 'seed.txt');
    const result = await queue({
      planGoal: planner({
        G1: (opts) => {
          // A hard link needs no privilege on Windows; a write through it would land in the checkout.
          linkSync(target, join(opts.cwd, 'kalfa.plan.json'));
          return planned(opts);
        },
      }),
    });

    expect(readFileSync(target, 'utf8')).toBe('seed\n');
    expect(goal('G1').status).toBe('failed');
    expect(goal('G1').reason).toMatch(/could not write the plan/);
    expect(goal('G2')).toMatchObject({ status: 'done' });
    expect(result.reason).toBe('no_pending');
    expectCheckoutUntouched();
  }, 120_000);

  it('stops resumably when a chain is interrupted, and --resume continues that chain', async () => {
    const controller = new AbortController();
    beforeBuild = () => controller.abort();
    const stopped = await queue({ signal: controller.signal });

    expect(stopped).toMatchObject({ reason: 'interrupted', resumable: true });
    const first = state();
    expect(first.lastStop?.reason).toBe('interrupted');
    expect(first.current).toMatchObject({ goalId: 'G1', phase: 'running' });
    const chainId = first.current!.chainId!;
    expect(readChains(cwd).find((chain) => chain.chainId === chainId)?.endReason).toBeUndefined();
    expect(goal('G1')).toMatchObject({ status: 'running', chainId });
    // The planning worktree stays while its chain can still resume.
    expect(existsSync(join(root, '.kalfa-worktrees', 'repo', `${first.queueId}-G1-plan`))).toBe(true);

    beforeBuild = () => undefined;
    chains.length = 0;
    const resumed = await queue({ resume: true });

    expect(resumed.reason).toBe('no_pending');
    expect(chains[0]).toMatchObject({ resume: true });
    expect(goal('G1')).toMatchObject({ status: 'done', chainId, endReason: 'converged' });
    expect(goal('G2').status).toBe('done');
    expect(isAncestor(goal('G1').finalBranch!, chainOf('G2').baseCommit)).toBe(true);
    expect(existsSync(join(root, '.kalfa-worktrees', 'repo', `${first.queueId}-G1-plan`))).toBe(false);
    expectCheckoutUntouched();
  }, 120_000);

  it('replans a goal whose planning was interrupted when the queue resumes', async () => {
    const controller = new AbortController();
    const stopped = await queue({
      signal: controller.signal,
      planGoal: planner({ G1: (opts) => { controller.abort(); return planned(opts); } }),
    });

    expect(stopped).toMatchObject({ reason: 'interrupted', resumable: true });
    const first = state();
    expect(first.current).toEqual({ goalId: 'G1', phase: 'planning', planCostUsd: 0.5 });
    expect(goal('G1').status).toBe('running');
    expect(chains).toHaveLength(0);
    const worktree = join(root, '.kalfa-worktrees', 'repo', `${first.queueId}-G1-plan`);
    expect(existsSync(worktree)).toBe(false);

    const resumed = await queue({ resume: true });

    expect(resumed.reason).toBe('no_pending');
    expect(goal('G1')).toMatchObject({ status: 'done', costUsd: expect.closeTo(1.01, 5) });
    expect(goal('G2').status).toBe('done');
    expect(state().costUsd).toBeCloseTo(goal('G1').costUsd! + goal('G2').costUsd!);
    expect(existsSync(worktree)).toBe(false);
    expectCheckoutUntouched();
  }, 120_000);

  it('removes its own leftover planning worktree after a crash and replans', async () => {
    await expect(queue({
      planGoal: planner({ G1: () => { throw new Error('planner crashed'); } }),
    })).rejects.toThrow('planner crashed');

    const first = state();
    expect(first.current).toMatchObject({ goalId: 'G1', phase: 'planning' });
    const worktree = join(root, '.kalfa-worktrees', 'repo', `${first.queueId}-G1-plan`);
    // The queue's own planning worktree is left behind, as a crash would leave it.
    expect(existsSync(worktree)).toBe(true);

    const resumed = await queue({ resume: true });

    expect(resumed.reason).toBe('no_pending');
    expect(state().goals.map((g) => g.status)).toEqual(['done', 'done']);
    expect(plannedOn.G1).toBe(head);
    expect(existsSync(worktree)).toBe(false);
    expectCheckoutUntouched();
  }, 120_000);

  it('never removes a dirty user worktree on a named branch at the planning path', async () => {
    await queue({
      planGoal: planner({ G1: () => ({ kind: 'unavailable', fatal: true, reason: 'logged out', costUsd: 0 }) }),
    });
    const worktree = join(root, '.kalfa-worktrees', 'repo', `${state().queueId}-G1-plan`);
    git('worktree', 'add', '-b', 'user-work', worktree, head);
    writeFileSync(join(worktree, 'wip.txt'), 'uncommitted\n');

    await expect(queue({ resume: true })).rejects.toThrow('refusing to create the planning worktree');

    expect(readFileSync(join(worktree, 'wip.txt'), 'utf8')).toBe('uncommitted\n');
    expect(git('-C', worktree, 'branch', '--show-current')).toBe('user-work');
    expect(git('worktree', 'list', '--porcelain')).toContain('branch refs/heads/user-work');
    expect(chains).toHaveLength(0);
    expect(goal('G1').status).toBe('running');
    expect(state().endReason).toBeUndefined();
    expectCheckoutUntouched();
  }, 120_000);

  it('never removes a user worktree that replaced its own leftover at the planning path', async () => {
    await expect(queue({
      planGoal: planner({ G1: () => { throw new Error('planner crashed'); } }),
    })).rejects.toThrow('planner crashed');
    const worktree = join(root, '.kalfa-worktrees', 'repo', `${state().queueId}-G1-plan`);
    expect(existsSync(worktree)).toBe(true);
    // The user clears the queue's leftover and puts a worktree of their own in its place.
    git('worktree', 'remove', '--force', worktree);
    git('worktree', 'add', '--detach', worktree, head);
    writeFileSync(join(worktree, 'wip.txt'), 'uncommitted\n');

    await expect(queue({ resume: true })).rejects.toThrow('refusing to create the planning worktree');

    expect(readFileSync(join(worktree, 'wip.txt'), 'utf8')).toBe('uncommitted\n');
    expect(git('worktree', 'list', '--porcelain')).toContain(`worktree ${git('-C', worktree, 'rev-parse', '--show-toplevel')}`);
    expect(chains).toHaveLength(0);
    expectCheckoutUntouched();
  }, 120_000);

  it('stops after --max-goals 1', async () => {
    const result = await queue({ maxGoals: 1 });

    expect(result.reason).toBe('max_goals');
    expect(state()).toMatchObject({ endReason: 'max_goals', maxGoals: 1 });
    expect(goal('G1').status).toBe('done');
    expect(goal('G2').status).toBe('pending');
    expect(state().finalBranch).toBe(goal('G1').finalBranch);
    expectCheckoutUntouched();
  }, 120_000);

  it('stops on --max-cost and gives each chain only what is left of the budget', async () => {
    // Planning costs 0.5 and each chain's builder 0.01.
    const result = await queue({ maxCostUsd: 0.505 });

    expect(result.reason).toBe('cost');
    expect(goal('G1').status).toBe('done');
    expect(goal('G2').status).toBe('pending');
    // Planning G1 spent 0.5 of 0.505 before its chain started.
    expect(chains[0]!.settings?.max_cost_usd).toBeCloseTo(0.005);
    expect(state().costUsd).toBeGreaterThanOrEqual(0.505);
    expect(chains).toHaveLength(1);
  }, 120_000);

  it('runs a hand-made plan that has not run first, and stacks the first goal on it', async () => {
    writeFileSync(join(cwd, 'kalfa.plan.json'), JSON.stringify({ version: 1, goal: 'Hand-made', tasks: [{ id: 'T1', title: 'Seed' }] }));
    git('add', 'kalfa.plan.json');
    git('commit', '-qm', 'hand-made plan');
    head = git('rev-parse', 'HEAD');

    await queue({ maxGoals: 1 });

    const initial = state().initialPlan!;
    expect(initial).toMatchObject({ endReason: 'converged' });
    expect(chains[0]!.startPoint).toBeUndefined();
    expect(plannedOn.G1).toBe(git('rev-parse', initial.finalBranch!));
    expect(isAncestor(initial.finalBranch!, chainOf('G1').baseCommit)).toBe(true);

    // The plan has now run, so a second queue starts straight with the goals.
    chains.length = 0;
    await queue({ maxGoals: 1 });
    expect(state().initialPlan).toBeUndefined();
    expect(chains[0]!.startPoint).toBeDefined();
  }, 120_000);

  describe('with isolation.gc.auto', () => {
    // Worktrees are kept at chain end (isolation.keep), so only gc can remove them.
    const gcConfig: KalfaConfig = ConfigSchema.parse({
      agents: { builder: { provider: 'claude' }, reviewer: { provider: 'claude' } },
      isolation: { mode: 'worktree', keep: true, gc: { auto: true, keep: 0 } },
      policy: { review: true, blocking_severity: 'blocker' },
    });
    const worktreeOf = (id: string): string => chainOf(id).runs[0]!.worktree;

    it("removes the queue's worktrees only at queue end, after REPORT.md, and chain-end gc spares earlier goals", async () => {
      // The gc seams only record: runAutopilot and runQueue turn anything a
      // collection throws into a warning, so an assertion there would vanish.
      const calls: string[] = [];
      /** At each chain-end gc, after it ran: does every goal that has a chain still have its worktree? */
      const sparedAtChainEnd: boolean[] = [];
      const chainGc: typeof collectGarbage = (...args) => {
        const totals = collectGarbage(...args);
        const queueState = state();
        calls.push(`chain ${queueState.current?.goalId}`);
        sparedAtChainEnd.push(queueState.goals.filter((candidate) => candidate.chainId)
          .every((candidate) => existsSync(chainOf(candidate.id).runs[0]!.worktree)));
        return totals;
      };
      let atQueueGc: { endReason?: string; report: boolean; g1: boolean } | undefined;
      const queueGc: typeof collectGarbage = (...args) => {
        calls.push('queue');
        atQueueGc = {
          ...(state().endReason ? { endReason: state().endReason } : {}),
          report: existsSync(join(cwd, '.kalfa', 'queue', state().queueId, 'REPORT.md')),
          g1: existsSync(worktreeOf('G1')),
        };
        return collectGarbage(...args);
      };

      const result = await queue({
        config: gcConfig,
        runChain: (opts) => runChain({ ...opts, collectGarbage: chainGc }),
        collectGarbage: queueGc,
      });

      expect(result).toMatchObject({ reason: 'no_pending', resumable: false });
      expect(calls).toEqual(['chain G1', 'chain G2', 'queue']);
      expect(sparedAtChainEnd).toEqual([true, true]);
      expect(atQueueGc).toEqual({ endReason: 'no_pending', report: true, g1: true });
      // G1's run is now an ordinary finished run; G2's is the current run and stays.
      expect(existsSync(worktreeOf('G1'))).toBe(false);
      expect(existsSync(worktreeOf('G2'))).toBe(true);
      expect(git('branch', '--list', goal('G1').finalBranch!)).not.toBe('');
      expect(output).toMatch(/gc: removed 1 worktrees, freed .+\nQueue report: /);
    }, 120_000);

    it('reports a failed queue-end gc as a warning and still ends the queue', async () => {
      const result = await queue({
        config: gcConfig,
        collectGarbage: () => { throw new Error('disk on fire'); },
      });
      expect(result).toMatchObject({ reason: 'no_pending', resumable: false });
      expect(state().endReason).toBe('no_pending');
      expect(output).toContain('kalfa: warning: gc failed: disk on fire\n');
      expect(output).toContain('Queue report: ');
    }, 120_000);

    it('does not collect when the queue stops resumably', async () => {
      let collected = 0;
      const result = await queue({
        config: gcConfig,
        planGoal: planner({ G1: () => ({ kind: 'unavailable', fatal: true, reason: 'planner unavailable: claude: down', costUsd: 0, attempts: 1 }) as never }),
        collectGarbage: (...args) => { collected++; return collectGarbage(...args); },
      });
      expect(result).toMatchObject({ resumable: true });
      expect(collected).toBe(0);
    }, 120_000);
  });
});
