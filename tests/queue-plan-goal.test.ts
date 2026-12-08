import { mkdirSync, mkdtempSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { ProviderFailure } from '../src/agents/provider-failure.js';
import type { AgentInvoker } from '../src/agents/provider.js';
import { ConfigSchema, type AgentConfig } from '../src/config/schema.js';
import { planGoal } from '../src/queue/plan-goal.js';
import type { Goal } from '../src/queue/schema.js';
import type { AgentRun } from '../src/types.js';

interface Stub {
  invoker: AgentInvoker;
  prompts: string[];
  agents: AgentConfig[];
  make: (agent: AgentConfig) => AgentInvoker;
}

function stubPlanner(replies: string[], providerFailure?: ProviderFailure): Stub {
  const prompts: string[] = [];
  const agents: AgentConfig[] = [];
  const invoker = {
    label: 'stub',
    provider: 'claude',
    invoke: async (prompt: string): Promise<AgentRun> => {
      const text = replies[Math.min(prompts.length, replies.length - 1)]!;
      prompts.push(prompt);
      return {
        text,
        ok: providerFailure === undefined,
        costUsd: 0.05,
        costKnown: true,
        durationMs: 10,
        ...(providerFailure ? { providerFailure, error: providerFailure.message } : {}),
      };
    },
  } as unknown as AgentInvoker;
  return {
    invoker,
    prompts,
    agents,
    make: (agent) => {
      agents.push(agent);
      return invoker;
    },
  };
}

const validPlan = JSON.stringify({
  version: 1,
  goal: 'do the thing',
  tasks: [{ id: 'T1', title: 'first', details: 'd', deps: [], files: [], acceptance: ['a'] }],
});

const config = ConfigSchema.parse({
  agents: { builder: { provider: 'claude' }, planner: { provider: 'codex', model: 'p-model' } },
  policy: { review: false },
});

const goal = (extra: Partial<Goal> = {}): Goal => ({ id: 'G1', goal: 'Add kalfa gc', status: 'running', ...extra });

let cwd: string;
beforeEach(() => {
  cwd = mkdtempSync(join(tmpdir(), 'kalfa-plan-goal-'));
});
afterEach(() => {
  rmSync(cwd, { recursive: true, force: true });
});

describe('planGoal', () => {
  it('plans a goal from a valid reply, with the configured planner and no interview', async () => {
    const stub = stubPlanner([validPlan]);
    const outcome = await planGoal({ goal: goal(), cwd, config, makePlanner: stub.make });

    expect(outcome).toEqual({
      kind: 'planned',
      plan: JSON.parse(validPlan),
      costUsd: expect.closeTo(0.05) as unknown as number,
      attempts: 1,
    });
    expect(stub.agents).toHaveLength(1);
    expect(stub.agents[0]!.provider).toBe('codex');
    expect(stub.agents[0]!.model).toBe('p-model');
    expect(stub.agents[0]!.sandbox).toBe('read-only');
    expect(stub.prompts).toHaveLength(1);
    expect(stub.prompts[0]).toContain('Add kalfa gc');
    expect(stub.prompts[0]).not.toContain('Ask only about things that');
    expect(stub.prompts[0]).not.toContain('Answers you were given');
  });

  it('is invalid after three replies that never validate', async () => {
    const stub = stubPlanner(['not json', '{"version":1}', 'still nothing']);
    const outcome = await planGoal({ goal: goal(), cwd, config, makePlanner: stub.make });

    expect(outcome.kind).toBe('invalid');
    if (outcome.kind !== 'invalid') return;
    expect(outcome.reason).toContain('did not produce a valid plan');
    expect(outcome.costUsd).toBeCloseTo(0.15);
    expect(stub.prompts).toHaveLength(3);
    for (const prompt of stub.prompts) expect(prompt).not.toContain('Ask only about things that');
  });

  it('is unavailable and fatal on a fatal provider failure, after one invoke', async () => {
    const stub = stubPlanner([''], { kind: 'fatal', message: 'Not logged in' });
    const outcome = await planGoal({ goal: goal(), cwd, config, makePlanner: stub.make });

    expect(outcome).toEqual({
      kind: 'unavailable',
      fatal: true,
      reason: 'planner unavailable: claude: Not logged in',
      costUsd: expect.closeTo(0.05) as unknown as number,
    });
    expect(stub.prompts).toHaveLength(1);
  });

  it('is unavailable and not fatal on a transient provider failure', async () => {
    const stub = stubPlanner([''], { kind: 'transient', message: 'rate limit' });
    const outcome = await planGoal({ goal: goal(), cwd, config, makePlanner: stub.make });

    expect(outcome.kind).toBe('unavailable');
    if (outcome.kind !== 'unavailable') return;
    expect(outcome.fatal).toBe(false);
    expect(outcome.reason).toBe('planner unavailable: claude: rate limit');
    expect(stub.prompts).toHaveLength(1);
  });

  it("names the goal's spec in the prompt and includes its text", async () => {
    mkdirSync(join(cwd, 'docs'));
    writeFileSync(join(cwd, 'docs', 'G.md'), '# GC\n\nNon-goal: no remote cleanup.\n');
    const stub = stubPlanner([validPlan]);
    const outcome = await planGoal({ goal: goal({ spec: 'docs/G.md' }), cwd, config, makePlanner: stub.make });

    expect(outcome.kind).toBe('planned');
    expect(stub.prompts[0]).toContain(
      'The document is docs/G.md in this repository; read it there as well.\n\n# GC\n\nNon-goal: no remote cleanup.',
    );
    expect(stub.prompts[0]).not.toContain('Ask only about things that');
  });

  it('fails a goal whose spec is missing without invoking the planner', async () => {
    const stub = stubPlanner([validPlan]);
    const outcome = await planGoal({ goal: goal({ spec: 'docs/missing.md' }), cwd, config, makePlanner: stub.make });

    expect(outcome).toEqual({
      kind: 'invalid',
      reason: 'spec docs/missing.md does not exist on the branch this goal builds on',
      costUsd: 0,
    });
    expect(stub.prompts).toHaveLength(0);
  });

  it.each(['../outside.md', 'docs/../../outside.md'])(
    'fails a goal whose spec %s escapes the repository without invoking the planner',
    async (spec) => {
      const stub = stubPlanner([validPlan]);
      const outcome = await planGoal({ goal: goal({ spec }), cwd, config, makePlanner: stub.make });

      expect(outcome).toEqual({ kind: 'invalid', reason: `spec ${spec} is outside the repository`, costUsd: 0 });
      expect(stub.prompts).toHaveLength(0);
    },
  );

  it('fails a goal whose spec is an absolute path outside the worktree', async () => {
    const elsewhere = mkdtempSync(join(tmpdir(), 'kalfa-plan-goal-out-'));
    try {
      const spec = join(elsewhere, 'abs.md');
      writeFileSync(spec, 'x');
      const stub = stubPlanner([validPlan]);
      const outcome = await planGoal({ goal: goal({ spec }), cwd, config, makePlanner: stub.make });

      expect(outcome).toEqual({ kind: 'invalid', reason: `spec ${spec} is outside the repository`, costUsd: 0 });
      expect(stub.prompts).toHaveLength(0);
    } finally {
      rmSync(elsewhere, { recursive: true, force: true });
    }
  });

  it('fails a goal whose spec is a directory link leading outside the worktree as outside, without invoking the planner', async () => {
    const elsewhere = mkdtempSync(join(tmpdir(), 'kalfa-plan-goal-out-'));
    try {
      symlinkSync(elsewhere, join(cwd, 'docs'), 'junction');
      const stub = stubPlanner([validPlan]);
      const outcome = await planGoal({ goal: goal({ spec: 'docs' }), cwd, config, makePlanner: stub.make });

      expect(outcome).toEqual({ kind: 'invalid', reason: 'spec docs is outside the repository', costUsd: 0 });
      expect(stub.prompts).toHaveLength(0);
    } finally {
      rmSync(join(cwd, 'docs'), { recursive: false, force: true });
      rmSync(elsewhere, { recursive: true, force: true });
    }
  });

  // Windows resolves the `..` in the link target lexically (the read, and realpathSync.native, both land
  // on the decoy inside the worktree), so the escape below exists only where the kernel follows links first.
  it.skipIf(process.platform === 'win32')(
    'fails a goal whose spec link climbs out through another link with .., and never reads the outside file',
    async () => {
      const elsewhere = mkdtempSync(join(tmpdir(), 'kalfa-plan-goal-out-'));
      try {
        mkdirSync(join(elsewhere, 'a'));
        writeFileSync(join(elsewhere, 'secret.md'), 'OUTSIDE SECRET');
        mkdirSync(join(cwd, 'docs'));
        // docs/x leads to <elsewhere>/a, so the kernel reads docs/x/../secret.md as <elsewhere>/secret.md,
        // while a lexical resolve of the link target lands on the decoy docs/secret.md.
        symlinkSync(join(elsewhere, 'a'), join(cwd, 'docs', 'x'), 'dir');
        writeFileSync(join(cwd, 'docs', 'secret.md'), 'decoy');
        symlinkSync('x/../secret.md', join(cwd, 'docs', 'spec.md'), 'file');
        const stub = stubPlanner([validPlan]);
        const outcome = await planGoal({ goal: goal({ spec: 'docs/spec.md' }), cwd, config, makePlanner: stub.make });

        expect(outcome).toEqual({ kind: 'invalid', reason: 'spec docs/spec.md is outside the repository', costUsd: 0 });
        expect(stub.prompts).toHaveLength(0);
      } finally {
        rmSync(elsewhere, { recursive: true, force: true });
      }
    },
  );

  it('accepts a root file whose name merely starts with two dots', async () => {
    writeFileSync(join(cwd, '..notes.md'), 'dotted');
    const stub = stubPlanner([validPlan]);
    const outcome = await planGoal({ goal: goal({ spec: '..notes.md' }), cwd, config, makePlanner: stub.make });

    expect(outcome.kind).toBe('planned');
    expect(stub.prompts[0]).toContain('The document is ..notes.md in this repository');
  });

  it('writes no files into the planning worktree', async () => {
    mkdirSync(join(cwd, 'docs'));
    writeFileSync(join(cwd, 'docs', 'G.md'), 'spec');
    const stub = stubPlanner(['bad', 'bad', 'bad']);
    await planGoal({ goal: goal({ spec: 'docs/G.md' }), cwd, config, makePlanner: stub.make });
    await planGoal({ goal: goal(), cwd, config, makePlanner: stubPlanner([validPlan]).make });

    expect(readdirSync(cwd, { recursive: true }).map(String).sort()).toEqual(['docs', join('docs', 'G.md')]);
  });
});
