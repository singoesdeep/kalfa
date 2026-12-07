import { execFileSync, spawnSync } from 'node:child_process';
import { chmodSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { delimiter, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AgentInvoker, parseClaudeStream, type InvokeOptions } from '../src/agents/provider.js';
import {
  classifyProviderFailure, codexProviderFailure, PROVIDER_FAILURE_PATTERNS,
} from '../src/agents/provider-failure.js';
import { renderStatus } from '../src/cli/status.js';
import { ConfigSchema } from '../src/config/schema.js';
import { Journal } from '../src/journal/journal.js';
import { PlanSchema } from '../src/plan/schema.js';
import { Runner } from '../src/runner/runner.js';
import { ensureStateDir } from '../src/state/dir.js';
import { readStateFile } from '../src/state/schema.js';
import { readRunRecord, StateStore } from '../src/state/store.js';
import type { AgentRun } from '../src/types.js';

const oauth = 'Failed to authenticate: OAuth session expired and could not be refreshed';
const examples: Record<(typeof PROVIDER_FAILURE_PATTERNS)[number]['id'], string> = {
  authentication: oauth,
  'missing-cli': "'claude' is not recognized as an internal or external command",
  'usage-limit': "You've hit your usage limit",
  'rate-limit': 'rate_limit_error: Rate limit reached for requests',
  overload: 'overloaded_error: Overloaded',
  'api-status': 'API Error: 503 Service Unavailable',
  network: 'fetch failed: read ECONNRESET',
};

describe('provider diagnostics', () => {
  it.each(PROVIDER_FAILURE_PATTERNS)('recognises $id', ({ id, kind, pattern }) => {
    const message = examples[id];
    expect(pattern.test(message)).toBe(true);
    expect(classifyProviderFailure(message)).toEqual({ kind, message });
  });

  it('uses the Claude terminal reason only on an error result', () => {
    const raw = { type: 'result', terminal_reason: 'rate_limit', result: 'Try again later' };
    expect(parseClaudeStream(JSON.stringify({ ...raw, is_error: true })).providerFailure)
      .toEqual({ kind: 'transient', message: raw.result });
    expect(parseClaudeStream(JSON.stringify({ ...raw, is_error: false })).providerFailure).toBeUndefined();
  });

  it('reads Codex error events and stderr, unless a turn completed', () => {
    const message = 'unexpected status 429 Too Many Requests';
    const failed = JSON.stringify({ type: 'turn.failed', error: { message } });
    const completed = JSON.stringify({ type: 'turn.completed' });
    const quoted = JSON.stringify({ type: 'item.completed', item: { type: 'agent_message', text: message } });
    expect(codexProviderFailure(failed, '')).toEqual({ kind: 'transient', message });
    expect(codexProviderFailure('', 'unexpected status 502 Bad Gateway')?.kind).toBe('transient');
    expect(codexProviderFailure(quoted, '')).toBeUndefined();
    expect(codexProviderFailure(`${failed}\n${completed}`, message)).toBeUndefined();
  });
});

let repo: string;
let now: number;
let waits: number[];
const minute = 60_000;
const git = (args: string[]): string => execFileSync('git', args, { cwd: repo, encoding: 'utf8' }).trim();

beforeEach(() => {
  repo = mkdtempSync(join(tmpdir(), 'kalfa-provider-'));
  git(['init', '-q']);
  git(['config', 'user.email', 'test@example.com']);
  git(['config', 'user.name', 'Test']);
  git(['config', 'commit.gpgsign', 'false']);
  git(['commit', '-q', '--allow-empty', '-m', 'seed']);
  now = Date.parse('2026-12-05T16:00:00Z');
  waits = [];
});

afterEach(() => {
  vi.unstubAllEnvs();
  rmSync(repo, { recursive: true, force: true });
});

const config = (minutes?: number, review = false) => ConfigSchema.parse({
  gates: [],
  agents: { builder: { provider: 'claude' }, ...(review ? { reviewer: { provider: 'codex' } } : {}) },
  policy: { review, max_attempts: 1, abort_after_consecutive_blocks: 1, provider_wait_minutes: minutes },
});
const plan = PlanSchema.parse({
  version: 1, goal: 'Build two tasks', tasks: [{ id: 'T1', title: 'First' }, { id: 'T2', title: 'Second', deps: ['T1'] }],
});

function harness(overrides: Partial<ConstructorParameters<typeof Runner>[0]> = {}) {
  const runId = overrides.runId ?? 'provider-test';
  const store = new StateStore(repo, runId, 'kalfa.plan.json');
  const journal = new Journal(repo, runId);
  const runner = new Runner({
    cwd: repo, config: config(), plan, planPath: 'kalfa.plan.json', runId, store, journal,
    providerClock: { now: () => now, sleep: async (ms) => { waits.push(ms); now += ms; } },
    ...overrides,
  });
  return { runner, store, journal };
}

function fakeProvider(provider: 'claude' | 'codex', body: string): void {
  const dir = ensureStateDir(repo);
  const script = join(dir, `fake-${provider}.cjs`);
  writeFileSync(script, `process.stdin.resume(); process.stdin.on('end', () => { ${body} });\n`);
  if (process.platform === 'win32') {
    writeFileSync(join(dir, `${provider}.cmd`), `@"${process.execPath}" "${script}" %*\r\n`);
  } else {
    const bin = join(dir, provider);
    writeFileSync(bin, `#!/bin/sh\nexec "${process.execPath}" "${script}" "$@"\n`);
    chmodSync(bin, 0o755);
  }
  vi.stubEnv('PATH', dir + delimiter + process.env.PATH);
}

const success = { text: 'done', ok: true, costUsd: 0, costKnown: true, durationMs: 1, toolEventsSupported: false };
function worker(
  build: (opts: InvokeOptions, prompt: string) => AgentRun | Promise<AgentRun>,
  provider = 'claude',
): AgentInvoker {
  return {
    provider, label: provider, invoke: async (prompt: string, opts: InvokeOptions) => build(opts, prompt),
  } as AgentInvoker;
}
function providerError(message: string): AgentRun {
  const providerFailure = classifyProviderFailure(message);
  if (!providerFailure) throw new Error(`unrecognised test failure: ${message}`);
  return { ...success, ok: false, text: message, providerFailure };
}
function writeChange(opts: InvokeOptions): AgentRun {
  writeFileSync(join(opts.cwd, 'work.txt'), git(['rev-parse', 'HEAD']));
  return success;
}

it('stops on the real Claude OAuth result and resumes the same run', async () => {
  const raw = { type: 'result', result: `${oauth}\nMore detail`, terminal_reason: 'api_error', is_error: true, total_cost_usd: 0 };
  fakeProvider('claude', `console.log(${JSON.stringify(JSON.stringify(raw))});`);
  const { runner, store, journal } = harness();
  const summary = await runner.run();
  expect(summary.stoppedEarly).toBe(`provider unavailable: claude: ${oauth}`);
  expect(summary.counts).toMatchObject({ pending: 2, blocked: 0, skipped: 0, running: 0 });
  expect(store.task('T1').attempts).toHaveLength(0);
  expect(waits).toEqual([]);
  expect(journal.read().filter((event) => event.type === 'provider_unavailable')).toHaveLength(1);
  expect(journal.read().some((event) => event.type === 'task_blocked')).toBe(false);
  const status = renderStatus(plan, store.run, false);
  expect(status).toContain(summary.stoppedEarly);
  expect(status).toContain('kalfa run --run-id provider-test');

  const resumed = harness({ makeInvoker: () => worker(writeChange) });
  expect((await resumed.runner.run()).counts.done).toBe(2);
  expect(resumed.store.run.stoppedEarly).toBeUndefined();
  expect(resumed.store.task('T1').attempts).toHaveLength(1);
});

it('prints the provider stop once, sends a failed notification, and accepts --run-id', () => {
  const dir = ensureStateDir(repo);
  const hook = join(dir, 'notify.cjs');
  const payload = join(dir, 'notify.json');
  writeFileSync(hook, `process.stdin.pipe(require('node:fs').createWriteStream(${JSON.stringify(payload)}));`);
  writeFileSync(join(repo, 'kalfa.yaml'), JSON.stringify({
    agents: { builder: { provider: 'claude' } }, gates: [], policy: { review: false },
    isolation: { mode: 'none' },
    notify: { command: `"${process.execPath}" "${hook}"`, on: ['failed'] },
  }));
  writeFileSync(join(repo, 'kalfa.plan.json'), JSON.stringify(plan));
  git(['add', '.']);
  git(['commit', '-qm', 'configure run']);
  const raw = { type: 'result', result: oauth, terminal_reason: 'api_error', is_error: true, total_cost_usd: 0 };
  fakeProvider('claude', `console.log(${JSON.stringify(JSON.stringify(raw))});`);

  const main = fileURLToPath(new URL('../src/cli/main.ts', import.meta.url));
  const tsx = pathToFileURL(createRequire(import.meta.url).resolve('tsx')).href;
  const cli = (...args: string[]) => spawnSync(process.execPath, ['--import', tsx, main, ...args], {
    cwd: repo, encoding: 'utf8', timeout: 15_000,
  });
  const stopped = cli('run');
  expect(stopped.status, stopped.stderr).toBe(1);
  const record = readRunRecord(repo)!;
  expect(stopped.stdout.match(/provider unavailable:/g)).toHaveLength(1);
  expect(stopped.stdout).toContain(`kalfa run --run-id ${record.runId}`);
  expect(JSON.parse(readFileSync(payload, 'utf8'))).toMatchObject({
    event: 'failed',
    stoppedEarly: `provider unavailable: claude: ${oauth}`,
    counts: { pending: 2, blocked: 0 },
  });

  fakeProvider('claude', `
    require('node:fs').appendFileSync('work.txt', 'change\\n');
    console.log(JSON.stringify({ type: 'result', result: 'done', is_error: false, total_cost_usd: 0 }));
  `);
  const resumed = cli('run', '--run-id', record.runId);
  expect(resumed.status, resumed.stderr).toBe(0);
  expect(Object.values(readRunRecord(repo)!.tasks).map(({ status }) => status)).toEqual(['done', 'done']);
});

it('retries within one attempt, using the full backoff cadence and the default policy', async () => {
  let calls = 0;
  const { runner, store, journal } = harness({
    makeInvoker: () => worker((opts) => ++calls <= 6 ? providerError('API Error: 503 Service Unavailable') : writeChange(opts)),
  });
  expect(config().policy.provider_wait_minutes).toBe(180);
  expect((await runner.run()).counts.done).toBe(2);
  expect(calls).toBe(8);
  expect(waits).toEqual([1, 2, 5, 10, 15, 15].map((n) => n * minute));
  expect(store.task('T1').attempts.map(({ attempt, outcome }) => ({ attempt, outcome })))
    .toEqual([{ attempt: 1, outcome: 'passed' }]);
  expect(journal.read().filter((event) => event.type === 'provider_wait').map((event) => event['waitMs']))
    .toEqual(waits);
});

it('stops at the wait limit without consuming a task attempt or trying the dependent', async () => {
  let calls = 0;
  const { runner, store } = harness({
    config: config(2),
    makeInvoker: () => worker(() => { calls += 1; return providerError('network error: read ECONNRESET'); }),
  });
  const summary = await runner.run();
  expect(calls).toBe(2);
  expect(waits).toEqual([minute, minute]);
  expect(summary.stoppedEarly).toBe('provider unavailable: claude: network error: read ECONNRESET');
  expect(summary.counts).toMatchObject({ pending: 2, blocked: 0, skipped: 0, running: 0 });
  expect(store.task('T1').attempts).toHaveLength(0);
});

function codexFailureHarness(minutes: number, errors: string[], stderr = '') {
  const events = errors.slice(0, -1).map((message) => ({ type: 'error', message }));
  const terminal = { type: 'turn.failed', error: { message: errors.at(-1) } };
  const stdout = [...events, terminal].map((event) => JSON.stringify(event)).join('\n');
  fakeProvider('codex', `
    console.log(${JSON.stringify(stdout)});
    process.stderr.write(${JSON.stringify(stderr)});
    process.exitCode = 1;
  `);
  return harness({
    config: ConfigSchema.parse({
      gates: [], agents: { builder: { provider: 'codex' } },
      policy: { review: false, provider_wait_minutes: minutes },
    }),
  });
}

it('uses the Codex usage-limit reset and stop reason after a reconnect event', async () => {
  const message = 'Usage limit reached. Resets at 2026-12-05T16:04:00Z.';
  const { runner, journal } = codexFailureHarness(3, ['Reconnecting...', `${message}\nMore detail`]);

  const summary = await runner.run();

  expect(waits).toEqual([3 * minute]);
  expect(summary.stoppedEarly).toBe(`provider unavailable: codex: ${message}`);
  expect(journal.read().filter((event) => event.type === 'provider_wait'))
    .toMatchObject([{ message, waitMs: 3 * minute }]);
});

it('stops without sleeping when Codex stderr has a fatal error and JSONL has a rate limit', async () => {
  const { runner } = codexFailureHarness(2, ['Rate limit reached'], 'Invalid API key');

  const summary = await runner.run();

  expect(waits).toEqual([]);
  expect(summary.stoppedEarly).toBe('provider unavailable: codex: Invalid API key');
});

it('reports the fatal stderr line, not an unrelated line before it, when JSONL has a rate limit', async () => {
  const { runner } = codexFailureHarness(2, ['Rate limit reached'], 'Reconnecting...\nInvalid API key');

  const summary = await runner.run();

  expect(waits).toEqual([]);
  expect(summary.stoppedEarly).toBe('provider unavailable: codex: Invalid API key');
});

it('keeps the reset hint that follows a matching Codex stderr line', async () => {
  const { runner, journal } = codexFailureHarness(
    3, ['Reconnecting...'], 'Reconnecting...\nUsage limit reached.\nResets at 2026-12-05T16:04:00Z.',
  );

  const summary = await runner.run();

  expect(waits).toEqual([3 * minute]);
  expect(summary.stoppedEarly).toBe('provider unavailable: codex: Usage limit reached.');
  expect(journal.read().filter((event) => event.type === 'provider_wait'))
    .toMatchObject([{ message: 'Usage limit reached.', waitMs: 3 * minute }]);
});

it('reports a Codex stderr status diagnostic that wraps across lines, not the line before it', async () => {
  const { runner, journal } = codexFailureHarness(3, ['Reconnecting...'], 'Reconnecting...\nHTTP error\n503\nRetry after 2 minutes');

  const summary = await runner.run();

  expect(summary.stoppedEarly).toBe('provider unavailable: codex: HTTP error');
  // The retry hint on a later line still sets the first wait.
  expect(journal.read().filter((event) => event.type === 'provider_wait')[0])
    .toMatchObject({ message: 'HTTP error', waitMs: 2 * minute });
});

it('reports a bare Codex stderr status line and its retry hint before a later HTTP error summary', async () => {
  const { runner, journal } = codexFailureHarness(
    3, ['Reconnecting...'], 'Reconnecting...\n503 Service Unavailable\nRetry after 2 minutes\nHTTP error 503',
  );

  const summary = await runner.run();

  expect(summary.stoppedEarly).toBe('provider unavailable: codex: 503 Service Unavailable');
  expect(journal.read().filter((event) => event.type === 'provider_wait')[0])
    .toMatchObject({ message: '503 Service Unavailable', waitMs: 2 * minute });
});

it('schedules a zone-less Codex ISO reset in the runner local zone', async () => {
  vi.stubEnv('TZ', 'America/Los_Angeles');
  const { runner, journal } = codexFailureHarness(4, ['Usage limit reached. Resets at 2026-12-05T08:04:00']);

  await runner.run();

  expect(waits).toEqual([4 * minute]);
  expect(journal.read().filter((event) => event.type === 'provider_wait'))
    .toMatchObject([{ waitMs: 4 * minute, retryAt: '2026-12-05T16:04:00.000Z' }]);
});

it.each([
  ['2026-12-05T16:04:00Z', 4, true],
  ['8:04am (America/Los_Angeles)', 4, true],
  ['2026-12-05T17:00:00Z', 10, false],
] as const)('honours reset at %s within the cap', async (reset, minutes, resumes) => {
  let calls = 0;
  const { runner } = harness({
    config: config(10),
    makeInvoker: () => worker((opts) =>
      ++calls === 1 ? providerError(`You've hit your usage limit · resets ${reset}`) : writeChange(opts)),
  });
  const summary = await runner.run();
  expect(waits).toEqual([minutes * minute]);
  expect(calls).toBe(resumes ? 3 : 1);
  expect(summary.counts.done).toBe(resumes ? 2 : 0);
  if (!resumes) expect(summary.stoppedEarly).toMatch(/^provider unavailable: claude:/);
});

it('parks a builder diff and retains its spend when review cannot start', async () => {
  const { runner, store } = harness({
    config: config(undefined, true),
    makeInvoker: (role) => role === 'builder'
      ? worker((opts) => ({ ...writeChange(opts), costUsd: 0.1 }))
      : worker(() => providerError('Invalid API key'), 'codex'),
  });
  const summary = await runner.run();
  expect(summary.stoppedEarly).toBe('provider unavailable: codex: Invalid API key');
  expect(store.task('T1')).toMatchObject({ status: 'pending', attempts: [], costUsd: 0.1 });
  expect(store.task('T1').stashRef).toBeTruthy();
  expect(git(['status', '--porcelain'])).toBe('');
});

it('stops parallel dispatch and leaves paused lanes pending for a resume', async () => {
  const parallel = ConfigSchema.parse({
    agents: { builder: { provider: 'claude' } }, gates: [], policy: { review: false, parallel: 2 },
  });
  const independent = PlanSchema.parse({
    version: 1, goal: 'Build in lanes',
    tasks: ['T1', 'T2', 'T3'].map((id) => ({ id, title: id })),
  });
  const workDir = join(ensureStateDir(repo), 'worktree');
  git(['worktree', 'add', '-b', 'kalfa/provider-test', workDir, 'HEAD']);
  const { runner, store, journal } = harness({
    config: parallel, plan: independent, workDir,
    makeInvoker: () => worker(() => providerError(oauth)),
  });
  const summary = await runner.run();
  expect(summary.counts).toMatchObject({ pending: 3, blocked: 0, running: 0 });
  expect(journal.read().filter((event) => event.type === 'provider_unavailable')).toHaveLength(1);
  expect(journal.read().filter((event) => event.type === 'task_start').map((event) => event.taskId))
    .not.toContain('T3');
  expect(store.task('T1').worktree).toBeTruthy();

  const resumed = harness({
    config: parallel, plan: independent, workDir,
    makeInvoker: () => worker((opts) => {
      writeFileSync(join(opts.cwd, `${opts.cwd.split(/[/\\]/).pop()}.txt`), 'done');
      return success;
    }),
  });
  expect((await resumed.runner.run()).counts.done).toBe(3);
});

it('pauses a lane whose review fails after another lane stopped the run', async () => {
  const parallel = ConfigSchema.parse({
    agents: { builder: { provider: 'claude' }, reviewer: { provider: 'codex' } },
    gates: [],
    policy: { review: true, parallel: 2, max_attempts: 1, abort_after_consecutive_blocks: 1 },
  });
  const independent = PlanSchema.parse({
    version: 1, goal: 'Build in lanes', tasks: ['T1', 'T2'].map((id) => ({ id, title: id })),
  });
  const workDir = join(ensureStateDir(repo), 'worktree');
  git(['worktree', 'add', '-b', 'kalfa/provider-test', workDir, 'HEAD']);
  let reviewStarted!: () => void;
  const reviewing = new Promise<void>((resolve) => (reviewStarted = resolve));
  let providerStopped!: () => void;
  const stopped = new Promise<void>((resolve) => (providerStopped = resolve));
  const { runner, store } = harness({
    config: parallel, plan: independent, workDir,
    onEvent: (event) => { if (event.type === 'provider_unavailable') providerStopped(); },
    makeInvoker: (role) => role === 'builder'
      ? worker(async (opts, prompt) => {
        if (/# Task T1:/.test(prompt)) {
          await reviewing;
          return providerError(oauth);
        }
        writeFileSync(join(opts.cwd, 'T2.txt'), 'done');
        return { ...success, costUsd: 0.1 };
      })
      : worker(async () => {
        reviewStarted();
        await stopped;
        return { ...success, ok: false, costUsd: 0.05, error: 'reviewer crashed' };
      }, 'codex'),
  });
  const summary = await runner.run();
  expect(summary.stoppedEarly).toMatch(/^provider unavailable: claude:/);
  expect(summary.counts).toMatchObject({ pending: 2, blocked: 0 });
  expect(store.task('T2')).toMatchObject({ status: 'pending', attempts: [] });
  expect(store.task('T2').costUsd).toBeCloseTo(0.15);
  expect(store.task('T2').worktree).toBeTruthy();
  expect(store.task('T2').blockedBranch).toBeUndefined();
});

it('loads and resumes the interrupted state fixture without rebuilding completed work', async () => {
  const path = fileURLToPath(new URL('./fixtures/state/interrupted-run.state.json', import.meta.url));
  const { record } = readStateFile(path)!;
  writeFileSync(join(ensureStateDir(repo), 'state.json'), JSON.stringify(record));
  const fixturePlan = PlanSchema.parse({
    version: 1, goal: 'Resume fixture', tasks: ['R1', 'R2', 'R5'].map((id) => ({ id, title: id })),
  });
  let calls = 0;
  const { runner, store } = harness({
    runId: record.runId, plan: fixturePlan,
    makeInvoker: () => worker((opts) => { calls += 1; return writeChange(opts); }),
  });
  expect((await runner.run()).counts.done).toBe(3);
  expect(calls).toBe(2);
  expect(store.task('R2')).toEqual(record.tasks['R2']);
});
