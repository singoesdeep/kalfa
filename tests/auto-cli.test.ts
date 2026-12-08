import { execFileSync } from 'node:child_process';
import { appendFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { stringify } from 'yaml';
import { AgentInvoker } from '../src/agents/provider.js';
import { readChains } from '../src/auto/state.js';
import { buildProgram } from '../src/cli/program.js';
import { showStatus } from '../src/cli/status.js';
import { watchRun } from '../src/cli/watch.js';
import { Journal } from '../src/journal/journal.js';
import { acquireLock } from '../src/state/lock.js';
import type { AgentRun, ReviewFinding } from '../src/types.js';

let root: string;
let cwd: string;
let previousExit: typeof process.exitCode;

const git = (...args: string[]): string => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
const plan = {
  version: 1, goal: 'Build through the CLI', tasks: [{ id: 'T1', title: 'Build the seed' }],
};
const config = (policy = {}, autopilot = {}) => ({
  agents: {
    builder: { provider: 'claude', model: 'builder-stub' },
    reviewer: { provider: 'claude', model: 'reviewer-stub' },
  },
  isolation: { mode: 'worktree' },
  policy: { review: true, blocking_severity: 'blocker', ...policy },
  autopilot,
});
const major: ReviewFinding = { severity: 'major', summary: 'Return a result', file: 'work.txt', line: 1 };
const success: AgentRun = { text: 'done', ok: true, costUsd: 0.01, costKnown: true, durationMs: 1, toolEventsSupported: false };

function fakeAgents(findings: ReviewFinding[]): void {
  let builds = 0;
  vi.spyOn(AgentInvoker.prototype, 'invoke').mockImplementation(async function (this: AgentInvoker, _, opts) {
    if (this.label.endsWith(':reviewer-stub')) {
      return { ...success, costUsd: 0, text: JSON.stringify({ findings }) };
    }
    writeFileSync(join(opts.cwd, 'work.txt'), `build ${++builds}\n`);
    return success;
  });
}

async function cli(...args: string[]): Promise<typeof process.exitCode> {
  await buildProgram().exitOverride().parseAsync(args, { from: 'user' });
  return process.exitCode;
}

function capture() {
  let stdout = '';
  let stderr = '';
  vi.spyOn(process.stdout, 'write').mockImplementation((chunk) => { stdout += String(chunk); return true; });
  vi.spyOn(process.stderr, 'write').mockImplementation((chunk) => { stderr += String(chunk); return true; });
  return { stdout: () => stdout, stderr: () => stderr };
}

beforeEach(() => {
  previousExit = process.exitCode;
  // realpath: on Windows tmpdir() can be an 8.3 short path (RUNNER~1) while
  // git reports worktrees by their long path.
  root = realpathSync.native(mkdtempSync(join(tmpdir(), 'kalfa-auto-cli-')));
  cwd = join(root, 'repo');
  mkdirSync(cwd);
  git('init', '-q');
  git('config', 'user.email', 'test@example.com');
  git('config', 'user.name', 'Test');
  git('config', 'commit.gpgsign', 'false');
  writeFileSync(join(cwd, 'kalfa.plan.json'), JSON.stringify(plan));
  writeFileSync(join(cwd, 'kalfa.yaml'), stringify(config()));
  git('add', '.');
  git('commit', '-qm', 'seed');
  vi.spyOn(process, 'cwd').mockReturnValue(cwd);
});

afterEach(() => {
  vi.restoreAllMocks();
  process.exitCode = previousExit;
  rmSync(root, { force: true, recursive: true });
});

it('lists every flag in auto help', async () => {
  let out = '';
  const program = buildProgram();
  program.commands.find((command) => command.name() === 'auto')!
    .exitOverride().configureOutput({ writeOut: (chunk) => { out += chunk; } });
  await expect(program.parseAsync(['auto', '--help'], { from: 'user' })).rejects.toMatchObject({ code: 'commander.helpDisplayed' });
  for (const flag of ['-c, --config', '-p, --plan', '--resume', '--max-rounds', '--fix-severity', '--max-cost', '-v, --verbose', '--jsonl', '--queue', '--max-goals']) {
    expect(out).toContain(flag);
  }
});

it.each([
  [['auto', '--queue', '--plan', 'other.json'], 'commander.conflictingOption'],
  [['auto', '--queue', '--max-goals', '0'], 'commander.invalidArgument'],
  [['auto', '--queue', '--resume', '--max-goals', '2'], 'commander.conflictingOption'],
])('refuses %j', async (args, code) => {
  const program = buildProgram();
  program.commands.find((command) => command.name() === 'auto')!
    .exitOverride().configureOutput({ writeErr: () => undefined });
  await expect(program.parseAsync(args, { from: 'user' })).rejects.toMatchObject({ code });
});

it('refuses --max-goals without --queue', async () => {
  const output = capture();
  expect(await cli('auto', '--max-goals', '2')).toBe(1);
  expect(output.stderr()).toContain('--max-goals needs --queue');
  expect(readChains(cwd)).toEqual([]);
});

it('runs a queue through the CLI: the hand-made plan first, then ends with no pending goals', async () => {
  const output = capture();
  fakeAgents([]);
  const head = git('rev-parse', 'HEAD');
  expect(await cli('auto', '--queue')).toBe(0);
  const [chain] = readChains(cwd);
  expect(chain?.endReason).toBe('converged');
  const stdout = output.stdout();
  expect(stdout).toContain(`round 0 · run ${chain!.chainId} · from ${head}`);
  expect(stdout).toContain('queue: no pending goals');
  expect(git('rev-parse', 'HEAD')).toBe(head);
});

it.each([
  ['converged', 0, [], {}, {}],
  ['max_rounds', 0, [major], { max_rounds: 0 }, {}],
  ['stalled', 0, [major], { stall_rounds: 1 }, {}],
  ['cost', 0, [major], { max_cost_usd: 0.01 }, {}],
  ['run_stopped', 1, [], {}, { max_run_cost_usd: 0.01 }],
  ['followup_failed', 1, [major], {}, {}],
] as const)('exits for %s through the CLI and writes the report', async (reason, exit, findings, autopilot, policy) => {
  const output = capture();
  writeFileSync(join(cwd, 'kalfa.yaml'), stringify(config(policy, autopilot)));
  if (reason === 'followup_failed') {
    writeFileSync(join(cwd, 'kalfa.findings.json'), '{malformed');
    git('add', 'kalfa.findings.json');
    git('commit', '-qm', 'malformed ledger');
  }
  fakeAgents([...findings]);
  expect(await cli('auto')).toBe(exit);
  const [chain] = readChains(cwd);
  expect(chain?.endReason).toBe(reason);
  const report = join(cwd, '.kalfa', 'auto', chain!.chainId, 'REPORT.md');
  expect(readFileSync(report, 'utf8')).toContain('## Rounds');
  const stdout = output.stdout();
  expect(stdout).toContain(`round 0 · run ${chain!.chainId} · from ${chain!.baseCommit}`);
  expect(stdout).toContain(`kalfa run ${chain!.chainId}\n${plan.goal}`);
  expect(stdout.trimEnd().endsWith(`Autopilot report: ${report}`)).toBe(true);
  if (reason === 'stalled') {
    expect(stdout).toContain(`round 1 · run ${chain!.runs[1]!.runId} · from ${chain!.runs[0]!.branch}`);
  }
});

it('persists CLI overrides and keeps prose off JSONL stdout', async () => {
  const output = capture();
  fakeAgents([major]);
  writeFileSync(join(cwd, 'custom.yaml'), stringify(config({}, { max_rounds: 4, fix_severity: 'minor', max_cost_usd: 10 })));
  writeFileSync(join(cwd, 'custom.json'), JSON.stringify({ ...plan, goal: 'Use the alternate plan' }));
  expect(await cli('auto', '-c', 'custom.yaml', '-p', 'custom.json', '--max-rounds', '0',
    '--fix-severity', 'major', '--max-cost', '2.5', '-v', '--jsonl')).toBe(0);
  const [chain] = readChains(cwd);
  expect(chain).toMatchObject({
    planPath: join(cwd, 'custom.json'), endReason: 'max_rounds',
    settings: { max_rounds: 0, fix_severity: 'major', max_cost_usd: 2.5 },
  });
  const events = output.stdout().trim().split('\n').map((line) => JSON.parse(line));
  expect(events.map((event) => event.type)).toEqual(expect.arrayContaining(['auto_start', 'auto_round', 'task_start', 'auto_end']));
  expect(events.at(-1)).toMatchObject({ type: 'auto_end', reason: 'max_rounds' });
  expect(output.stderr()).toContain('round 0 ·');
  expect(output.stderr()).toContain('Autopilot report: ');
  expect(await cli('auto', '--resume', '-c', 'custom.yaml')).toBe(1);
  expect(output.stderr()).toContain('already ended (max_rounds)');
});

it('keeps the chain journal valid when a redaction pattern matches a whole serialized field', async () => {
  const output = capture();
  writeFileSync(join(cwd, 'kalfa.yaml'), stringify({
    ...config(), observability: { redact_patterns: ['"max_rounds":\\d+'] },
  }));
  fakeAgents([]);
  expect(await cli('auto')).toBe(0);
  expect(output.stderr()).not.toContain('kalfa: ');
  const [chain] = readChains(cwd);
  expect(chain?.endReason).toBe('converged');
  const events = new Journal(cwd, chain!.chainId).read();
  const start = events.find((event) => event.type === 'auto_start');
  expect(start).toMatchObject({ chainId: chain!.chainId, settings: { max_rounds: '[redacted]' } });
  expect(JSON.stringify(start)).not.toMatch(/"max_rounds":\d/);
  expect(events).toContainEqual(expect.objectContaining({ type: 'auto_end', reason: 'converged' }));
});

it('reports a provider failure through auto and status watch', async () => {
  capture();
  const message = 'Failed to authenticate: expired login';
  vi.spyOn(AgentInvoker.prototype, 'invoke').mockResolvedValue({
    ...success, text: message, ok: false, costUsd: 0, providerFailure: { kind: 'fatal', message },
  });
  expect(await cli('auto')).toBe(1);
  const [chain] = readChains(cwd);
  expect(chain?.endReason).toBe('provider_unavailable');
  let watched = '';
  const journal = new Journal(cwd, chain!.chainId);
  journal.event('provider_wait', { provider: 'claude', message: 'overloaded', waitMs: 1000 });
  for (let i = 0; i < 6; i += 1) journal.event('phase', { phase: 'gate' });
  const events = journal.read();
  const end = events.find((event) => event.type === 'auto_end');
  expect(end).toMatchObject({ reason: 'provider_unavailable' });
  writeFileSync(journal.path, events.filter((event) => event !== end).map((event) => `${JSON.stringify(event)}\n`).join(''));
  const release = acquireLock(cwd, { command: 'kalfa auto', runId: chain!.chainId });
  // Finish after watch reads the backlog, while it checks the owner's liveness.
  expect(await watchRun({
    cwd, tty: false, json: false, write: (line) => { watched += line; },
    isAlive: () => {
      appendFileSync(journal.path, `${JSON.stringify(end)}\n`);
      release();
      return false;
    },
  })).toBe(2);
  expect(watched).toContain(`provider unavailable: claude: ${message}`);
  expect(watched).toContain('provider wait: claude: overloaded — 1s');
  expect(watched).toContain('ended · provider_unavailable');
});

it('stops through the CLI, records an interruption and resumes the same chain', async () => {
  const output = capture();
  let agentStarted!: () => void;
  const started = new Promise<void>((resolve) => { agentStarted = resolve; });
  const invoke = vi.spyOn(AgentInvoker.prototype, 'invoke').mockImplementation(async (_, opts) => {
    if (!opts.signal?.aborted) {
      await new Promise<void>((resolve) => {
        opts.signal!.addEventListener('abort', () => resolve(), { once: true });
        agentStarted();
      });
    }
    return { ...success, ok: false, costUsd: 0, text: 'interrupted' };
  });
  let autoCode: typeof process.exitCode;
  const running = cli('auto', '--max-rounds', '0').then((code) => { autoCode = code; });
  await Promise.race([started, running]);
  expect(invoke).toHaveBeenCalled();
  expect(await cli('stop')).toBe(0);
  await running;
  expect(autoCode).toBe(130);
  const [chain] = readChains(cwd);
  expect(chain).toMatchObject({ phase: 'run', lastStop: 'interrupted' });
  expect(chain?.endReason).toBeUndefined();
  const journal = new Journal(cwd, chain!.chainId);
  expect(journal.read()).toContainEqual(expect.objectContaining({ type: 'auto_end', reason: 'interrupted' }));
  expect(readFileSync(join(cwd, '.kalfa', 'auto', chain!.chainId, 'REPORT.md'), 'utf8')).toMatch(/^# interrupted/);
  expect(output.stdout()).toContain('resume with: kalfa auto --resume');

  invoke.mockRestore();
  fakeAgents([major]);
  expect(await cli('auto', '--resume')).toBe(0);
  expect(readChains(cwd)).toEqual([expect.objectContaining({
    chainId: chain!.chainId, endReason: 'max_rounds', settings: expect.objectContaining({ max_rounds: 0 }),
  })]);
});

it.each([
  ['an explicit lastStop', false, 'interrupted'],
  ['no lastStop and the round running', true, 'the previous invocation exited before recording a stop'],
])('prints a resume line through the CLI, and no end line before the round, when resuming with %s', async (_, crashed, reason) => {
  const output = capture();
  let agentStarted!: () => void;
  const started = new Promise<void>((resolve) => { agentStarted = resolve; });
  const invoke = vi.spyOn(AgentInvoker.prototype, 'invoke').mockImplementation(async (_, opts) => {
    if (!opts.signal?.aborted) {
      await new Promise<void>((resolve) => {
        opts.signal!.addEventListener('abort', () => resolve(), { once: true });
        agentStarted();
      });
    }
    return { ...success, ok: false, costUsd: 0, text: 'interrupted' };
  });
  const running = cli('auto', '--max-rounds', '0');
  await Promise.race([started, running]);
  expect(await cli('stop')).toBe(0);
  expect(await running).toBe(130);
  const [chain] = readChains(cwd);
  expect(chain).toMatchObject({ phase: 'run', lastStop: 'interrupted' });
  if (crashed) {
    // Simulate a process that died mid-round before recording its stop.
    const chainFile = join(cwd, '.kalfa', 'auto', `${chain!.chainId}.json`);
    const saved = JSON.parse(readFileSync(chainFile, 'utf8'));
    delete saved.lastStop;
    saved.runs[0].status = 'running';
    writeFileSync(chainFile, JSON.stringify(saved));
  }

  invoke.mockRestore();
  fakeAgents([]);
  const offset = output.stdout().length;
  expect(await cli('auto', '--resume')).toBe(0);
  const lines = output.stdout().slice(offset).split('\n');
  const resumeLine = `resuming chain ${chain!.chainId} at round 0 (run), last stopped: ${reason}`;
  expect(lines.filter((line) => line === resumeLine)).toHaveLength(1);
  const roundStart = lines.findIndex((line) => line.startsWith('round 0 · run '));
  expect(roundStart).toBeGreaterThan(lines.indexOf(resumeLine));
  expect(lines.slice(0, roundStart).filter((line) => line.includes('ended ·'))).toEqual([]);
  expect(lines.filter((line) => line.includes('ended ·'))).toEqual([`autopilot ${chain!.chainId} ended · converged · ${chain!.runs[0]!.branch}`]);
});

async function until(condition: () => boolean): Promise<void> {
  for (let i = 0; i < 400 && !condition(); i += 1) await new Promise((resolve) => setTimeout(resolve, 25));
  expect(condition()).toBe(true);
}

const stopRequested = (): boolean => readdirSync(join(cwd, '.kalfa')).some((name) => name.startsWith('auto-stop-'));

it('does not report a stop as an interruption when autopilot ends during its terminal notification', async () => {
  const output = capture();
  const release = join(root, 'release');
  const hook = join(root, 'hook.cjs');
  writeFileSync(hook, [
    "const { existsSync } = require('node:fs');",
    "if (process.env.KALFA_EVENT === 'auto_end') {",
    `  const timer = setInterval(() => { if (existsSync(${JSON.stringify(release)})) clearInterval(timer); }, 20);`,
    '}',
  ].join('\n'));
  writeFileSync(join(cwd, 'kalfa.yaml'), stringify({
    ...config(), notify: { command: `node "${hook}"`, on: [], timeout_ms: 20000 },
  }));
  git('commit', '-qam', 'notify hook');
  fakeAgents([]);
  let autoCode: typeof process.exitCode;
  const running = cli('auto', '--max-rounds', '3').then((code) => { autoCode = code; });
  try {
    await until(() => readChains(cwd)[0]?.endReason === 'converged');
    const before = output.stdout().length;
    const stopping = cli('stop');
    await until(stopRequested);
    writeFileSync(release, '');
    await running;
    expect(await stopping).toBe(1);
    expect(autoCode).toBe(0);
    const stopOutput = output.stdout().slice(before);
    expect(stopOutput).toContain('released its lock without recording an interruption');
    expect(stopOutput).not.toContain('resume with: kalfa auto --resume');
    expect(readChains(cwd)[0]).toMatchObject({ endReason: 'converged' });
  } finally {
    writeFileSync(release, '');
    await running.catch(() => undefined);
  }
});

it('does not report a stop as an interruption when the interruption checkpoint cannot be written', async () => {
  const output = capture();
  let agentStarted!: () => void;
  const started = new Promise<void>((resolve) => { agentStarted = resolve; });
  vi.spyOn(AgentInvoker.prototype, 'invoke').mockImplementation(async (_, opts) => {
    if (!opts.signal?.aborted) {
      await new Promise<void>((resolve) => {
        opts.signal!.addEventListener('abort', () => resolve(), { once: true });
        agentStarted();
      });
    }
    return { ...success, ok: false, costUsd: 0, text: 'interrupted' };
  });
  // The failed checkpoint write ends `kalfa auto` itself with an error.
  const running = cli('auto', '--max-rounds', '0').catch(() => undefined);
  await Promise.race([started, running]);
  const [chain] = readChains(cwd);
  const report = join(cwd, '.kalfa', 'auto', chain!.chainId, 'REPORT.md');
  rmSync(report, { force: true });
  mkdirSync(report, { recursive: true });
  const before = output.stdout().length;
  expect(await cli('stop')).toBe(1);
  await running;
  const stopOutput = output.stdout().slice(before);
  expect(stopOutput).toContain('released its lock without recording an interruption');
  expect(stopOutput).not.toContain('resume with: kalfa auto --resume');
  expect(readChains(cwd)[0]?.lastStop).toBeUndefined();
});

it('adds status metadata only when the latest run belongs to a chain', async () => {
  const output = capture();
  fakeAgents([]);
  expect(await cli('auto', '--max-rounds', '3')).toBe(0);
  const [chain] = readChains(cwd);
  expect(await cli('status', '--json')).toBe(0);
  const json = output.stdout().slice(output.stdout().lastIndexOf('\n{') + 1);
  expect(JSON.parse(json).autopilot).toEqual({
    chainId: chain!.chainId, round: 0, maxRounds: 3, phase: 'ended', endReason: 'converged',
  });

  expect(await cli('run', '--run-id', '20000101-000000')).toBe(0);
  let prose = '';
  expect(showStatus({ cwd, json: false, planPath: 'kalfa.plan.json', write: (line) => { prose += line; } })).toBe(0);
  expect(prose).not.toMatch(/^autopilot /m);
  let standalone = '';
  expect(showStatus({ cwd, json: true, planPath: 'kalfa.plan.json', write: (line) => { standalone += line; } })).toBe(0);
  expect(JSON.parse(standalone)).not.toHaveProperty('autopilot');
});

it('resumes a stopped follow-up round with kalfa run from the plan recovered as the README says', async () => {
  capture();
  writeFileSync(join(cwd, 'kalfa.yaml'), stringify({ ...config(), isolation: { mode: 'worktree', keep: false } }));
  git('commit', '-qam', 'remove finished worktrees');
  let builds = 0;
  const message = 'Failed to authenticate: expired login';
  vi.spyOn(AgentInvoker.prototype, 'invoke').mockImplementation(async function (this: AgentInvoker, _, opts) {
    if (this.label.endsWith(':reviewer-stub')) {
      return { ...success, costUsd: 0, text: JSON.stringify({ findings: builds === 1 ? [major] : [] }) };
    }
    if (++builds === 2) return { ...success, text: message, ok: false, costUsd: 0, providerFailure: { kind: 'fatal', message } };
    writeFileSync(join(opts.cwd, 'work.txt'), `build ${builds}\n`);
    return success;
  });
  expect(await cli('auto')).toBe(1);
  const [chain] = readChains(cwd);
  expect(chain?.endReason).toBe('provider_unavailable');
  const round = chain!.runs[1]!;
  expect(round.parentRunId).toBe(chain!.chainId);
  // With isolation.keep: false the clean worktree is gone, plan and all.
  expect(existsSync(round.worktree)).toBe(false);
  vi.spyOn(process, 'exit').mockImplementation((code) => { throw new Error(`exit ${code}`); });
  await expect(cli('run', '--run-id', round.runId, '--plan', join(round.worktree, 'kalfa.plan.json')))
    .rejects.toThrow('exit 1');

  // The documented recovery: the round's starting commit holds its plan.
  const readme = readFileSync(new URL('../README.md', import.meta.url), 'utf8').replace(/\s+/g, ' ');
  expect(readme).toContain('git show <baseCommit>:kalfa.plan.json > .kalfa/round-plan.json');
  expect(readme).toContain('kalfa run --run-id <id> --plan .kalfa/round-plan.json');
  let status = '';
  expect(showStatus({ cwd, json: true, planPath: 'kalfa.plan.json', write: (line) => { status += line; } })).toBe(0);
  const { runId, baseCommit } = JSON.parse(status) as { runId: string; baseCommit: string };
  expect(runId).toBe(round.runId);
  expect(baseCommit).toBe(round.startPoint);
  writeFileSync(join(cwd, '.kalfa', 'round-plan.json'), git('show', `${baseCommit}:kalfa.plan.json`));

  process.exitCode = undefined;
  expect(await cli('run', '--run-id', runId, '--plan', '.kalfa/round-plan.json')).not.toBe(1);
  const resumed = JSON.parse(readFileSync(join(cwd, '.kalfa', 'state.json'), 'utf8')) as {
    runId: string; finishedAt?: string; tasks: Record<string, { status: string }>;
  };
  expect(resumed.runId).toBe(round.runId);
  expect(resumed.finishedAt).toBeDefined();
  expect(Object.values(resumed.tasks).map((task) => task.status)).toEqual(['done']);
});

it('gives the run preflight warnings on stderr in JSONL mode', async () => {
  const output = capture();
  mkdirSync(join(cwd, 'docs'));
  writeFileSync(join(cwd, 'docs', 'SPEC.md'), '# Spec\n');
  writeFileSync(join(cwd, 'package-lock.json'), '{}\n');
  git('add', '.');
  git('commit', '-qm', 'spec and lockfile');
  writeFileSync(join(cwd, 'docs', 'SPEC.md'), '# Spec\n\nAn edit the agents never see.\n');
  fakeAgents([]);
  expect(await cli('auto', '--jsonl')).toBe(0);
  const stderr = output.stderr();
  expect(stderr).toContain('warning: uncommitted changes in your checkout are NOT part of this run');
  expect(stderr).toContain('The agents will not see docs/SPEC.md.');
  expect(stderr).toContain('warning: isolation.setup is empty, but this project has a lockfile.');
  expect(stderr).toContain('setup: ["npm ci"]');
  expect(stderr.indexOf('isolation.setup is empty')).toBe(stderr.lastIndexOf('isolation.setup is empty'));
  for (const line of output.stdout().trim().split('\n')) expect(() => JSON.parse(line)).not.toThrow();
  expect(output.stdout()).not.toContain('warning:');
});

it('points a stopped round at the branch once autopilot removes its worktree', async () => {
  const output = capture();
  writeFileSync(join(cwd, 'kalfa.yaml'), stringify({ ...config(), isolation: { mode: 'worktree', keep: false } }));
  git('commit', '-qam', 'remove finished worktrees');
  const message = 'Failed to authenticate: expired login';
  vi.spyOn(AgentInvoker.prototype, 'invoke').mockResolvedValue({
    ...success, text: message, ok: false, costUsd: 0, providerFailure: { kind: 'fatal', message },
  });
  expect(await cli('auto')).toBe(1);
  const [chain] = readChains(cwd);
  expect(chain?.endReason).toBe('provider_unavailable');
  const round = chain!.runs[0]!;
  expect(existsSync(round.worktree)).toBe(false);
  const stdout = output.stdout();
  expect(stdout).toContain(`read git show ${round.branch}:docs/adr/README.md for what it decided instead of asking`);
  const reads = stdout.split('\n').filter((line) => line.startsWith('read '));
  expect(reads.length).toBeGreaterThan(0);
  for (const line of reads) expect(line).toMatch(new RegExp(`^read git show ${round.branch}:`));
  // Autopilot removes the worktree before the command returns, so the round
  // summary must not send operators into it.
  expect(stdout).not.toContain(`cd "${round.worktree}"`);
  expect(stdout).toContain(`worktree  ${round.worktree}  (removed — the branch still has everything)`);
});

it('points a stopped round at its worktree when cleanup keeps it', async () => {
  const output = capture();
  // Leaves uncommitted work in the final worktree just before autopilot's
  // cleanup, so `git worktree remove` refuses and the worktree stays.
  const hook = join(root, 'dirty.cjs');
  writeFileSync(hook, [
    "const { writeFileSync } = require('node:fs');",
    "const { join } = require('node:path');",
    "if (process.env.KALFA_EVENT === 'auto_end') {",
    "  writeFileSync(join(process.env.KALFA_WORKTREE, 'uncommitted.txt'), 'only here');",
    '}',
  ].join('\n'));
  writeFileSync(join(cwd, 'kalfa.yaml'), stringify({
    ...config(), isolation: { mode: 'worktree', keep: false }, notify: { command: `node "${hook}"`, on: [] },
  }));
  git('commit', '-qam', 'remove finished worktrees');
  const message = 'Failed to authenticate: expired login';
  vi.spyOn(AgentInvoker.prototype, 'invoke').mockResolvedValue({
    ...success, text: message, ok: false, costUsd: 0, providerFailure: { kind: 'fatal', message },
  });
  expect(await cli('auto')).toBe(1);
  const [chain] = readChains(cwd);
  expect(chain?.endReason).toBe('provider_unavailable');
  const round = chain!.runs[0]!;
  expect(existsSync(join(round.worktree, 'uncommitted.txt'))).toBe(true);
  const stdout = output.stdout();
  expect(stdout).toContain(`kalfa: kept the worktree at ${round.worktree}`);
  expect(stdout).not.toContain('(removed — the branch still has everything)');
  expect(stdout).toContain(`worktree  ${round.worktree}\n`);
  expect(stdout).toContain(`cd "${round.worktree}"`);
  expect(stdout).toContain(`read ${join(round.worktree, 'docs/adr/README.md')} for what it decided instead of asking`);
  expect(stdout).not.toContain(`git show ${round.branch}:`);
  // The location lines follow the cleanup that decided them.
  expect(stdout.indexOf('kalfa: kept the worktree')).toBeLessThan(stdout.indexOf(`worktree  ${round.worktree}`));
});
