import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { AgentInvoker, InvokeOptions } from '../src/agents/provider.js';
import { runAutopilot } from '../src/auto/index.js';
import { ConfigSchema, type KalfaConfig } from '../src/config/schema.js';
import { Journal } from '../src/journal/journal.js';
import { runQueue, type QueueOptions } from '../src/queue/engine.js';
import type { GoalPlanOutcome, PlanGoalOptions } from '../src/queue/plan-goal.js';
import { readQueues } from '../src/queue/state.js';
import { Runner, type RunnerOptions } from '../src/runner/runner.js';
import type { AgentRun } from '../src/types.js';

/**
 * docs/QUEUE.md Q2, "Report and status": a queue's REPORT.md, its journal
 * events and its one `queue_end` notification, from a real queue run with
 * stubbed agents against a real git repository.
 */

let root: string;
let cwd: string;
let inbox: string;
let config: KalfaConfig;
let output: string;

const git = (...args: string[]): string => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();

const agentResult = (text: string, costUsd = 0.01): AgentRun => ({
  text, costUsd, ok: true, costKnown: true, durationMs: 1, toolEventsSupported: false,
});
const stub = (invoke: (prompt: string, opts: InvokeOptions) => AgentRun): AgentInvoker =>
  ({ provider: 'claude', label: 'stub', invoke: async (prompt: string, opts: InvokeOptions) => invoke(prompt, opts) }) as AgentInvoker;

let built = 0;
/** A real autopilot chain whose builder writes one file and whose reviewer finds nothing. */
const runChain: typeof runAutopilot = (opts) => runAutopilot({
  ...opts, write: () => undefined,
  run: async (run: RunnerOptions) => new Runner({
    ...run,
    makeInvoker: (role) => role === 'reviewer'
      ? stub(() => agentResult(JSON.stringify({ findings: [] }), 0))
      : stub((_prompt, invocation) => {
        writeFileSync(join(invocation.cwd, `built-${++built}.txt`), `${run.plan.goal}\n`);
        return agentResult('done');
      }),
  }).run(),
});

const planned = (opts: PlanGoalOptions): GoalPlanOutcome => ({
  kind: 'planned', costUsd: 0.5, attempts: 1,
  plan: { version: 1, goal: opts.goal.goal, tasks: [{ id: 'T1', title: `Build ${opts.goal.id}` }] } as never,
});
const planner = (outcomes: Record<string, (opts: PlanGoalOptions) => GoalPlanOutcome> = {}) =>
  async (opts: PlanGoalOptions): Promise<GoalPlanOutcome> => (outcomes[opts.goal.id] ?? planned)(opts);

const queue = (overrides: Partial<QueueOptions> = {}) => runQueue({
  cwd, config, runChain, planGoal: planner(), write: (text) => { output += text; }, ...overrides,
});

/** Every delivery the notify hook received: its payload plus the KALFA_EVENT it saw. */
const deliveries = (): Array<Record<string, unknown>> => existsSync(inbox)
  ? readFileSync(inbox, 'utf8').trim().split('\n').map((line) => JSON.parse(line) as Record<string, unknown>)
  : [];
const queueEvents = (queueId: string) => new Journal(cwd, queueId).read().filter((event) => event.type.startsWith('queue_'));

beforeEach(() => {
  built = 0;
  output = '';
  root = mkdtempSync(join(tmpdir(), 'kalfa-queue-report-'));
  cwd = join(root, 'repo');
  mkdirSync(cwd);
  inbox = join(root, 'inbox.jsonl');
  const hook = join(root, 'notify.cjs');
  // One appended line per invocation, so the test can count them.
  writeFileSync(hook, `const fs = require('node:fs');
const payload = JSON.parse(fs.readFileSync(0, 'utf8'));
fs.appendFileSync(${JSON.stringify(inbox)}, JSON.stringify({ ...payload, env: process.env.KALFA_EVENT }) + '\\n');
`);
  config = ConfigSchema.parse({
    agents: { builder: { provider: 'claude' }, reviewer: { provider: 'claude' } },
    isolation: { mode: 'worktree' },
    policy: { review: true, blocking_severity: 'blocker' },
    notify: { command: `"${process.execPath}" "${hook}"`, timeout_ms: 20_000 },
  });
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
      { id: 'G3', goal: 'Add the third feature', status: 'pending' },
    ],
  }, null, 2)}\n`);
  git('add', '.');
  git('commit', '-qm', 'seed');
});

afterEach(() => rmSync(root, { recursive: true, force: true }));

describe('queue report, journal and notify', () => {
  it('writes REPORT.md, journals every goal phase and one queue_end, and notifies once', async () => {
    const result = await queue({
      planGoal: planner({ G2: () => ({ kind: 'invalid', reason: 'the plan did not validate', costUsd: 0.25 }) }),
    });
    expect(result).toMatchObject({ reason: 'no_pending', resumable: false });
    const state = readQueues(cwd)[0]!;
    const [g1, g2, g3] = state.goals;
    expect([g1!.status, g2!.status, g3!.status]).toEqual(['done', 'failed', 'done']);
    expect(state.finalBranch).toBe(g3!.finalBranch);

    // REPORT.md
    const reportPath = join(cwd, '.kalfa', 'queue', state.queueId, 'REPORT.md');
    expect(output).toContain(`Queue report: ${reportPath}\n`);
    const report = readFileSync(reportPath, 'utf8');
    expect(report.split('\n')[0]).toContain(`# Queue ${state.queueId}`);
    expect(report.split('\n')[0]).toContain('no_pending');
    const goalLines = report.split('\n').filter((line) => /^\| G\d /.test(line));
    expect(goalLines).toHaveLength(3);
    expect(goalLines[0]).toMatch(/^\| G1 \| done \| 0 \| \$0\.\d{4} \| converged \| Add the first feature \|$/);
    expect(goalLines[1]).toBe('| G2 | failed | - | $0.2500 | failed: the plan did not validate | Add the second feature |');
    expect(goalLines[2]).toMatch(/^\| G3 \| done \| 0 \| \$0\.\d{4} \| converged \| Add the third feature \|$/);
    expect(report).toContain(`Final branch: ${g3!.finalBranch}`);
    expect(report).toContain(`git switch ${g3!.finalBranch}`);
    expect(report).toContain(`git merge ${g3!.finalBranch}`);
    expect(report).toContain("holds every done goal's work");
    for (const goal of [g1!, g3!]) {
      const link = `../../auto/${goal.chainId}/REPORT.md`;
      expect(report).toContain(`- ${goal.id} · chain ${goal.chainId}: [REPORT.md](${link})`);
      expect(existsSync(resolve(dirname(reportPath), link))).toBe(true);
    }
    expect(report).not.toContain('- G2 · chain');

    // Journal
    const events = queueEvents(state.queueId);
    expect(events.map((event) => event.type === 'queue_goal' ? `${String(event['goalId'])}:${String(event['phase'])}` : event.type))
      .toEqual([
        'queue_start',
        'G1:planning', 'G1:running', 'G1:done',
        'G2:planning', 'G2:failed',
        'G3:planning', 'G3:running', 'G3:done',
        'queue_end',
      ]);
    expect(events[0]).toMatchObject({ queueId: state.queueId, goals: 3 });
    expect(events.filter((event) => event.type === 'queue_end')).toHaveLength(1);
    expect(events.at(-1)).toMatchObject({
      queueId: state.queueId, reason: 'no_pending', done: 2, failed: 1, costUsd: state.costUsd, finalBranch: g3!.finalBranch,
    });

    // Notify: once for the queue, whatever the chains fired for themselves.
    const ends = deliveries().filter((delivery) => delivery['event'] === 'queue_end');
    expect(ends).toHaveLength(1);
    expect(ends[0]).toMatchObject({
      env: 'queue_end', queueId: state.queueId, reason: 'no_pending', done: 2, failed: 1,
      costUsd: state.costUsd, finalBranch: g3!.finalBranch, reportPath,
    });
    expect(deliveries().filter((delivery) => delivery['env'] === 'queue_end')).toHaveLength(1);
  }, 120_000);

  it('reports a resumable stop once with its reason, and the resumed queue reports its own end', async () => {
    const stopped = await queue({
      planGoal: planner({ G1: () => ({ kind: 'unavailable', fatal: true, reason: 'planner unavailable: claude: logged out', costUsd: 0 }) }),
    });
    expect(stopped).toMatchObject({ reason: 'provider_unavailable', resumable: true });
    const { queueId } = readQueues(cwd)[0]!;
    const reportPath = join(cwd, '.kalfa', 'queue', queueId, 'REPORT.md');
    const report = readFileSync(reportPath, 'utf8');
    expect(report.split('\n')[0]).toContain('provider_unavailable');
    expect(report).toContain('planner unavailable: claude: logged out');
    expect(report).toContain('kalfa auto --queue --resume');
    expect(report.split('\n').filter((line) => /^\| G\d /.test(line))).toHaveLength(3);

    let events = queueEvents(queueId);
    expect(events.map((event) => event.type)).toEqual(['queue_start', 'queue_goal', 'queue_end']);
    expect(events[1]).toMatchObject({ goalId: 'G1', phase: 'planning' });
    expect(events[2]).toMatchObject({ reason: 'provider_unavailable', done: 0, failed: 0 });
    expect(deliveries().filter((delivery) => delivery['event'] === 'queue_end')).toEqual([
      expect.objectContaining({ env: 'queue_end', reason: 'provider_unavailable', queueId }),
    ]);

    const resumed = await queue({ resume: true });
    expect(resumed).toMatchObject({ reason: 'no_pending', resumable: false });
    events = queueEvents(queueId).slice(3);
    expect(events.filter((event) => event.type === 'queue_end')).toEqual([
      expect.objectContaining({ reason: 'no_pending', done: 3, failed: 0 }),
    ]);
    expect(deliveries().filter((delivery) => delivery['event'] === 'queue_end').map((delivery) => delivery['reason']))
      .toEqual(['provider_unavailable', 'no_pending']);
    expect(readFileSync(reportPath, 'utf8').split('\n')[0]).toContain('no_pending');
  }, 120_000);
});
