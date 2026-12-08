import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { stringify } from 'yaml';
import { AgentInvoker } from '../src/agents/provider.js';
import { buildProgram } from '../src/cli/program.js';
import { ConfigSchema, type AgentConfig } from '../src/config/schema.js';
import { runDoctor, type ProbeResult } from '../src/doctor/doctor.js';
import { configuredPlannerAgent, plannerAgent } from '../src/plan/generate.js';
import { replanAgent } from '../src/plan/replan.js';
import type { AgentRun } from '../src/types.js';

const WRITE_TOOLS = ['Edit', 'Write', 'NotebookEdit', 'MultiEdit'];

const configWith = (planner?: Record<string, unknown>) =>
  ConfigSchema.parse({
    agents: { builder: { provider: 'claude' }, ...(planner ? { planner } : {}) },
    policy: { review: false },
  });

describe('configuredPlannerAgent', () => {
  it('is exactly plannerAgent(model) when no planner is configured', () => {
    expect(configuredPlannerAgent(undefined)).toEqual(plannerAgent());
    expect(configuredPlannerAgent(undefined, 'opus-x')).toEqual(plannerAgent('opus-x'));
    expect(configuredPlannerAgent(configWith(), 'opus-x')).toEqual(plannerAgent('opus-x'));
  });

  it.each(['workspace-write', 'danger-full-access'])('forces a codex planner configured %s to read-only', (sandbox) => {
    const agent = configuredPlannerAgent(configWith({ provider: 'codex', sandbox }));
    expect(agent.provider).toBe('codex');
    expect(agent.sandbox).toBe('read-only');
  });

  it('holds a bypassPermissions claude planner to acceptEdits without the write tools', () => {
    const agent = configuredPlannerAgent(
      configWith({ provider: 'claude', permission_mode: 'bypassPermissions', disallowed_tools: ['Bash'] }),
    );
    expect(agent.provider).toBe('claude');
    expect(agent.permission_mode).toBe('acceptEdits');
    expect(agent.disallowed_tools).toEqual(expect.arrayContaining(['Bash', ...WRITE_TOOLS]));
  });

  it('lets --model override the configured model', () => {
    const config = configWith({ provider: 'codex', model: 'gpt-configured' });
    expect(configuredPlannerAgent(config).model).toBe('gpt-configured');
    expect(configuredPlannerAgent(config, 'gpt-flag').model).toBe('gpt-flag');
  });

  it('lets an explicitly empty --model replace the configured model', () => {
    const config = configWith({ provider: 'codex', model: 'gpt-configured' });
    expect(configuredPlannerAgent(config, '').model).toBe('');
    expect(configuredPlannerAgent(config, undefined).model).toBe('gpt-configured');
  });
});

describe('replanAgent', () => {
  it('runs a codex planner override read-only', () => {
    const config = ConfigSchema.parse({
      agents: { builder: { provider: 'claude' }, planner: { provider: 'codex', sandbox: 'danger-full-access' } },
      policy: { review: false },
    });
    expect(replanAgent(config)).toEqual(configuredPlannerAgent(config));
    expect(replanAgent(config).sandbox).toBe('read-only');
  });

  it('falls back to the default planner on a claude builder model', () => {
    const config = ConfigSchema.parse({
      agents: { builder: { provider: 'claude', model: 'builder-model' } },
      policy: { review: false },
    });
    expect(replanAgent(config)).toEqual(plannerAgent('builder-model'));
  });
});

describe('kalfa plan and kalfa spec', () => {
  let root: string;
  let cwd: string;
  let previousExit: typeof process.exitCode;
  let seen: AgentConfig[];

  const git = (...args: string[]): string => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
  const planReply = JSON.stringify({
    version: 1,
    goal: 'Add a greeting',
    tasks: [{ id: 'T1', title: 'Add the greeting', details: 'Write greet() in src/greet.ts.' }],
  });
  const specReply = JSON.stringify({
    prd: '# Product Requirements\n\nA greeting for the user.\n\n## Success criteria\n\n- it greets',
    spec: '# Specification\n\n## Behaviour\n\nIt greets.\n\n## Non-goals\n\n- farewells',
  });

  const stubPlanner = (text: string): void => {
    vi.spyOn(AgentInvoker.prototype, 'invoke').mockImplementation(async function (this: AgentInvoker) {
      // The agent the command built, as the invoker holds it.
      seen.push((this as unknown as { agent: AgentConfig }).agent);
      const run: AgentRun = { text, ok: true, costUsd: 0, costKnown: true, durationMs: 1, toolEventsSupported: false };
      return run;
    });
  };

  const cli = async (...args: string[]): Promise<void> => {
    await buildProgram().exitOverride().parseAsync(args, { from: 'user' });
  };

  const writeConfig = (planner?: Record<string, unknown>): void => {
    writeFileSync(
      join(cwd, 'kalfa.yaml'),
      stringify({ agents: { builder: { provider: 'claude' }, ...(planner ? { planner } : {}) }, policy: { review: false } }),
    );
  };

  beforeEach(() => {
    previousExit = process.exitCode;
    seen = [];
    root = realpathSync.native(mkdtempSync(join(tmpdir(), 'kalfa-planner-config-')));
    cwd = join(root, 'repo');
    mkdirSync(cwd);
    git('init', '-q');
    git('config', 'user.email', 'test@example.com');
    git('config', 'user.name', 'Test');
    git('config', 'commit.gpgsign', 'false');
    writeFileSync(join(cwd, 'README.md'), '# repo\n');
    git('add', '.');
    git('commit', '-qm', 'seed');
    vi.spyOn(process, 'cwd').mockReturnValue(cwd);
    vi.spyOn(process.stdout, 'write').mockImplementation(() => true);
    vi.spyOn(process.stderr, 'write').mockImplementation(() => true);
  });

  afterEach(() => {
    vi.restoreAllMocks();
    process.exitCode = previousExit;
    rmSync(root, { force: true, recursive: true });
  });

  it('plan uses a codex agents.planner, read-only, and writes the plan from its reply', async () => {
    writeConfig({ provider: 'codex', model: 'gpt-planner', sandbox: 'workspace-write' });
    stubPlanner(planReply);
    await cli('plan', '--no-interview', 'Add a greeting');
    expect(seen.length).toBeGreaterThan(0);
    for (const agent of seen) {
      expect(agent.provider).toBe('codex');
      expect(agent.sandbox).toBe('read-only');
      expect(agent.model).toBe('gpt-planner');
    }
    const written = JSON.parse(readFileSync(join(cwd, 'kalfa.plan.json'), 'utf8'));
    expect(written.tasks[0].id).toBe('T1');
  });

  it('plan --model overrides the configured planner model', async () => {
    writeConfig({ provider: 'codex', model: 'gpt-planner' });
    stubPlanner(planReply);
    await cli('plan', '--no-interview', '-m', 'gpt-flag', 'Add a greeting');
    expect(seen.map((a) => a.model)).toEqual(seen.map(() => 'gpt-flag'));
    expect(seen.length).toBeGreaterThan(0);
    for (const agent of seen) {
      expect(agent.provider).toBe('codex');
      expect(agent.sandbox).toBe('read-only');
      expect(agent.model).toBe('gpt-flag');
    }
  });

  it('plan with an explicitly empty --model drops the configured planner model', async () => {
    writeConfig({ provider: 'codex', model: 'gpt-planner' });
    stubPlanner(planReply);
    await cli('plan', '--no-interview', '-m', '', 'Add a greeting');
    expect(seen.length).toBeGreaterThan(0);
    for (const agent of seen) expect(agent.model).toBe('');
  });

  it('plan uses exactly the default planner without agents.planner', async () => {
    writeConfig();
    stubPlanner(planReply);
    await cli('plan', '--no-interview', '-m', 'opus-x', 'Add a greeting');
    expect(seen.length).toBeGreaterThan(0);
    for (const agent of seen) expect(agent).toEqual(plannerAgent('opus-x'));
  });

  it('plan uses exactly the default planner with no kalfa.yaml at all', async () => {
    stubPlanner(planReply);
    await cli('plan', '--no-interview', 'Add a greeting');
    expect(seen.length).toBeGreaterThan(0);
    for (const agent of seen) expect(agent).toEqual(plannerAgent());
    expect(existsSync(join(cwd, 'kalfa.plan.json'))).toBe(true);
  });

  it('plan fails with the config error when kalfa.yaml does not load', async () => {
    writeFileSync(join(cwd, 'kalfa.yaml'), stringify({ agents: { planner: { provider: 'nobody' } } }));
    stubPlanner(planReply);
    let stderr = '';
    vi.spyOn(process.stderr, 'write').mockImplementation((chunk) => { stderr += String(chunk); return true; });
    vi.spyOn(process, 'exit').mockImplementation(((code?: number) => {
      throw new Error(`exit ${code}`);
    }) as never);
    await expect(cli('plan', '--no-interview', 'Add a greeting')).rejects.toThrow('exit 1');
    expect(stderr).toContain('kalfa.yaml is not valid');
    expect(seen).toEqual([]);
    expect(existsSync(join(cwd, 'kalfa.plan.json'))).toBe(false);
  });

  it('spec uses a codex agents.planner, read-only', async () => {
    writeConfig({ provider: 'codex', sandbox: 'danger-full-access' });
    stubPlanner(specReply);
    await cli('spec', '--no-interview', 'Add a greeting');
    expect(seen.length).toBeGreaterThan(0);
    for (const agent of seen) {
      expect(agent.provider).toBe('codex');
      expect(agent.sandbox).toBe('read-only');
    }
    expect(existsSync(join(cwd, 'docs', 'SPEC.md'))).toBe(true);
  });

  it('spec uses exactly the default planner without agents.planner', async () => {
    writeConfig();
    stubPlanner(specReply);
    await cli('spec', '--no-interview', 'Add a greeting');
    expect(seen.length).toBeGreaterThan(0);
    for (const agent of seen) expect(agent).toEqual(plannerAgent());
  });
});

describe('kalfa doctor and the planner', () => {
  let repo: string;

  afterEach(() => {
    rmSync(repo, { recursive: true, force: true });
  });

  const doctor = async (planner?: Record<string, unknown>, builder = 'claude') => {
    repo = mkdtempSync(join(tmpdir(), 'kalfa-doctor-planner-'));
    writeFileSync(
      join(repo, 'kalfa.yaml'),
      stringify({ agents: { builder: { provider: builder }, ...(planner ? { planner } : {}) }, policy: { review: false } }),
    );
    // Only the builder's CLI is on PATH.
    const probe = async (binary: string): Promise<ProbeResult> =>
      binary === builder ? { found: true, version: '1.0.0' } : { found: false };
    return runDoctor({ cwd: repo, probe });
  };

  it('shows a configured codex planner and requires the codex CLI', async () => {
    const report = await doctor({ provider: 'codex', model: 'gpt-planner' });
    const config = report.checks.find((c) => c.id === 'config');
    expect(config?.lines).toContain('planner   codex (gpt-planner)');
    expect(report.checks.find((c) => c.id === 'cli-codex')?.status).toBe('fail');
  });

  it('shows the default claude planner when none is configured', async () => {
    const report = await doctor();
    const config = report.checks.find((c) => c.id === 'config');
    expect(config?.lines).toContain('planner   claude (default)');
    expect(report.checks.find((c) => c.id === 'cli-codex')?.status).not.toBe('fail');
    expect(report.checks.find((c) => c.id === 'cli-claude')?.status).toBe('ok');
  });

  it('requires the claude CLI for the default planner under a codex builder', async () => {
    const report = await doctor(undefined, 'codex');
    const config = report.checks.find((c) => c.id === 'config');
    expect(config?.lines).toContain('planner   claude (default)');
    expect(report.checks.find((c) => c.id === 'cli-claude')?.status).toBe('fail');
    expect(report.checks.find((c) => c.id === 'cli-codex')?.status).toBe('ok');
  });
});
