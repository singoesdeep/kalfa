import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { appendFileSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { installDom, type StubElement } from './panel-dom-stub.js';
import { cleanup, fabricate, panel, put, RUN_ID, type Panel } from './panel-repo.js';
import { checkFindings } from '../src/review/claims.js';
import { parseMarkdown } from '../internal/panelui/ui/js/lib/markdown.js';
import { parseRoute } from '../internal/panelui/ui/js/lib/routes.js';

/**
 * Review findings 20261204-171053:P5:2-8, through the History view and its
 * viewers against a panel serving a fabricated run: gate results joined from
 * the journal, evidence links to one stream, silent gates, the review
 * artifact as the writer writes it, long tool transcripts, and markdown
 * inline syntax across a soft line break.
 */

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;

installDom();

let p: Panel;
let overview: Any;
const api = {
  async get(path: string) {
    const res = await p.get(path);
    if (res.status >= 400) throw Object.assign(new Error(res.body?.error?.message ?? `HTTP ${res.status}`), { status: res.status });
    return res.body;
  },
  post: async () => {
    throw new Error('the reading views never post');
  },
};

async function settle(el: StubElement): Promise<void> {
  for (let i = 0; i < 80; i += 1) {
    await new Promise((r) => setTimeout(r, 10));
    if (el.querySelectorAll('.state--loading').length === 0) return;
  }
}

async function history(segments: string[], viewApi = api): Promise<StubElement> {
  const mod = await import('../internal/panelui/ui/js/views/history.js');
  const v = mod.render({ api: viewApi, store: { state: { overview } }, segments, navigate: () => {} });
  await settle(v.el);
  expect(v.el.querySelectorAll('.state--error').map((e: StubElement) => e.textContent)).toEqual([]);
  return v.el;
}

const ART = `.kalfa/runs/${RUN_ID}/artifacts/R5`;
const TOOL_ROWS = 2005;

/** Each gate in the open gate viewer: [name, result status, its text]. */
const gateItems = (el: StubElement): Array<[string, string, string]> =>
  el.querySelectorAll('section.viewer li.gate-item').map((g) => [g.querySelector('strong')!.textContent, g.querySelector('.badge')!.dataset['status'] as string, g.textContent]);

beforeAll(async () => {
  const { cwd, journal } = fabricate();
  const statePath = join(cwd, '.kalfa', 'state.json');
  const state = JSON.parse(readFileSync(statePath, 'utf8'));
  const base = state.tasks.R2.attempts[0];
  const at = (n: number, extra: Record<string, unknown>): Any => ({ ...base, attempt: n, artifactsDir: `${ART}/${n}`, ...extra });
  state.tasks.R5 = {
    id: 'R5',
    status: 'running',
    costUsd: 0,
    durationMs: 0,
    attempts: [
      // Passed in its lane, failed when it landed: the record holds the landing results.
      at(1, {
        outcome: 'gate_failed',
        landing: 'reverted',
        gates: [
          { name: 'unit tests', ok: false, exitCode: 1, output: 'landing broke', durationMs: 70 },
          { name: 'e2e', ok: false, exitCode: -1, output: '', durationMs: 0, skipped: true },
        ],
      }),
      // Gates that printed nothing, and a review in the writer's format.
      at(2, { outcome: 'review_failed', gates: [{ name: 'lint', ok: true, exitCode: 0, output: '', durationMs: 5 }], reviewFindings: 3, blockingFindings: 1 }),
      // A reverted landing the journal says nothing about.
      at(3, { outcome: 'gate_failed', landing: 'reverted', gates: [{ name: 'unit tests', ok: false, exitCode: 3, output: '', durationMs: 9 }] }),
      at(4, { outcome: 'gate_failed', landing: 'conflict', gates: [
        { name: 'unit tests', ok: true, exitCode: 0, output: 'passed', durationMs: 15 },
        { name: 'lint', ok: true, exitCode: 0, output: '', durationMs: 5 },
      ] }),
      at(5, { outcome: 'agent_failed', artifactsDir: undefined, gates: [] }),
      at(6, { outcome: 'agent_failed', gates: [] }),
    ],
  };
  put(cwd, '.kalfa/state.json', JSON.stringify(state, null, 2));

  put(cwd, `${ART}/1/gates/unit_tests.stdout.log`, 'lane: 12 passed\n');
  put(cwd, `${ART}/1/landing-gates/unit_tests.stdout.log`, 'combined: 1 failed\n');
  put(cwd, `${ART}/1/landing-gates/unit_tests.stderr.log`, 'AssertionError: expected 3, got -1 after landing\n');
  put(cwd, `${ART}/1/setup/setup-1.stdout.log`, '# npm ci\n');
  put(
    cwd,
    `${ART}/1/decision.json`,
    JSON.stringify({
      taskId: 'R5',
      attempt: 1,
      outcome: 'gate_failed',
      next: 'retry',
      reason: 'gates failed after landing',
      evidence: [`${ART}/1/landing-gates/unit_tests.stdout.log`, `${ART}/1/landing-gates/unit_tests.stderr.log`],
    }),
  );
  put(cwd, `${ART}/3/landing-gates/unit_tests.stdout.log`, 'combined: failed\n');
  put(cwd, `${ART}/4/gates/unit_tests.stdout.log`, 'passed\n');
  put(cwd, `${ART}/6/gates/build.stdout.log`, 'build output without a result\n');
  put(cwd, `${ART}/6/builder.report.md`, 'Path: `a\\\nb`\n');

  // The review artifact exactly as src/review/review.ts writes it.
  const checked = checkFindings(
    [
      { severity: 'blocker', summary: 'README is claimed changed.', file: 'README.md', claim: 'file_changed' },
      { severity: 'blocker', summary: 'add returns the wrong sign.', file: 'src/add.ts', line: 3, claim: 'file_changed' },
      { severity: 'major', summary: 'Negative numbers are untested.', claim: 'other' },
    ],
    ['src/add.ts'],
  );
  put(cwd, `${ART}/2/review.findings.json`, `${JSON.stringify({ findings: checked.all, discarded: checked.discarded }, null, 2)}\n`);
  put(cwd, `${ART}/2/builder.tools.jsonl`, Array.from({ length: TOOL_ROWS }, (_, i) => JSON.stringify({ at: '2026-12-01T12:30:00.000Z', name: 'Bash', detail: `step ${i + 1}` })).join('\n') + '\n');

  put(cwd, `.kalfa/runs/${RUN_ID}/setup/setup-1.stdout.log`, '# npm ci\n');
  const ev = (e: Record<string, unknown>): string => JSON.stringify({ at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, ...e });
  appendFileSync(
    journal,
    [
      ev({ type: 'setup_finished', command: 'npm ci', index: 0, ok: true, exitCode: 0, durationMs: 1200, stdoutPath: `.kalfa/runs/${RUN_ID}/setup/setup-1.stdout.log` }),
      ev({ type: 'setup_finished', taskId: 'R5', command: 'npm ci', index: 0, ok: false, exitCode: 2, durationMs: 300, stdoutPath: `${ART}/1/setup/setup-1.stdout.log`, stderrPath: `${ART}/1/setup/setup-1.stderr.log` }),
      ev({ type: 'gates_done', taskId: 'R5', attempt: 1, phase: 'gate', results: [{ name: 'unit tests', ok: true, exitCode: 0, durationMs: 50 }] }),
      ev({ type: 'landing_gates', taskId: 'R5', attempt: 1, over: ['R2'], commit: 'abc', results: [{ name: 'unit tests', ok: false, exitCode: 1, command: 'npm test' }, { name: 'e2e', ok: false, exitCode: -1, command: 'npm run e2e' }] }),
      ev({ type: 'task_worktree', taskId: 'R5', attempt: 5 }),
      ev({ type: 'setup_finished', taskId: 'R5', index: 0, ok: true, exitCode: 0, durationMs: 300 }),
      ev({ type: 'attempt_start', taskId: 'R5', attempt: 5 }),
      ev({ type: 'task_worktree', taskId: 'R5', attempt: 6 }),
      ev({ type: 'attempt_start', taskId: 'R5', attempt: 6 }),
      ev({ type: 'gates_done', taskId: 'R5', attempt: 6, results: [null, { name: 'lint', ok: true, exitCode: 0 }] }),
    ]
      .map((l) => `${l}\n`)
      .join(''),
  );
  p = await panel(cwd);
  overview = (await p.get('/api/overview')).body;
});

afterAll(cleanup);

describe('History gate results (P5:2)', () => {
  it('shows a gate that passed in the lane and failed at landing under the phase that ran it', async () => {
    const lane = await history([RUN_ID, 'R5', '1', 'gates']);
    expect(lane.querySelector('.view-head')!.textContent).toContain('Reverted at landing');
    expect(gateItems(lane).map(([n, s]) => [n, s])).toEqual([['unit tests', 'passed']]);
    const landing = await history([RUN_ID, 'R5', '1', 'landing-gates']);
    expect(gateItems(landing).map(([n, s, t]) => [n, s, t.includes('exit 1')])).toEqual([
      ['unit tests', 'failed', true],
      ['e2e', 'skip', false],
    ]);
  });

  it("joins a task's setup results from the journal, and the run's setup on the run page", async () => {
    const setup = await history([RUN_ID, 'R5', '1', 'setup']);
    expect(gateItems(setup).map(([n, s, t]) => [n, s, t.includes('exit 2')])).toEqual([['setup-1', 'failed', true]]);
    const run = await history([RUN_ID]);
    const items = run.querySelectorAll('li.gate-item');
    expect(items.map((g) => [g.querySelector('strong')!.textContent, g.querySelector('.badge')!.dataset['status']])).toContainEqual(['setup-1', 'passed']);
    expect(run.textContent).toContain('setup/setup.log');
  });

  it('falls back to the record for a reverted landing the journal does not cover', async () => {
    const landing = await history([RUN_ID, 'R5', '3', 'landing-gates']);
    expect(gateItems(landing).map(([n, s, t]) => [n, s, t.includes('exit 3')])).toEqual([['unit tests', 'failed', true]]);
  });

  it('shows persisted lane gates after a landing conflict when the journal is unavailable', async () => {
    const viewApi = {
      ...api,
      async get(path: string) {
        if (path.startsWith('/api/journal?')) throw new Error('journal unavailable');
        return api.get(path);
      },
    };
    const lane = await history([RUN_ID, 'R5', '4', 'gates'], viewApi);
    expect(gateItems(lane).map(([name, status]) => [name, status])).toEqual([['unit tests', 'passed'], ['lint', 'passed']]);
    expect(lane.textContent).toContain('gates/unit_tests.stdout.log');
    expect(lane.textContent).toContain('It printed nothing.');
    expect(lane.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
  });

  it('drops the earlier landing result when a resumed execution repeats the attempt number', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const combined = { name: 'combined', ok: false, exitCode: 1 };
    const record = { ...task.attempts[0], attempt: 1, outcome: 'gate_failed', landing: 'reverted', gates: [{ ...combined, durationMs: 20 }] };
    task.attempts = [record];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_worktree') + event('attempt_start') +
      event('landing_gates', { results: [combined] }));
    const server = await panel(cwd);
    const viewApi = { ...api, get: async (url: string) => (await server.get(url)).body };
    const route = [RUN_ID, 'R2', '1', 'landing-gates'];
    const before = await history(route, viewApi);
    expect(gateItems(before).map(([name, status]) => [name, status])).toEqual([['combined', 'failed']]);

    appendFileSync(journal, event('task_worktree') + event('attempt_start'));
    task.attempts.push({ ...record, outcome: 'agent_failed', landing: undefined, gates: [] });
    put(cwd, path, JSON.stringify(state));
    const after = await history(route, viewApi);
    expect(after.querySelector('.view-head')!.textContent).toContain('Builder failed');
    expect(after.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
  });

  it('hides the earlier landing result while the resumed execution of the attempt is still running (20261206-001551:P1.6:1)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const combined = { name: 'combined', ok: false, exitCode: 1 };
    // The record's result differs from the journal's, to show which one History uses.
    const record = { ...task.attempts[0], attempt: 1, outcome: 'gate_failed', landing: 'reverted', gates: [{ ...combined, exitCode: 3, durationMs: 20 }] };
    task.attempts = [record];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_worktree') + event('attempt_start') +
      event('landing_gates', { results: [combined] }) + event('landing_reverted', { with: ['R1'] }));
    const server = await panel(cwd);
    const viewApi = { ...api, get: async (url: string) => (await server.get(url)).body };
    const route = [RUN_ID, 'R2', '1', 'landing-gates'];
    const before = await history(route, viewApi);
    // The execution ended, so its record applies.
    expect(gateItems(before).map(([name, status, text]) => [name, status, text.includes('exit 3')])).toEqual([['combined', 'failed', true]]);

    // Resumed: the attempt number starts again, and its record is only
    // written once the builder returns. Until then the old record is stale.
    appendFileSync(journal, event('task_worktree') + event('attempt_start'));
    const running = await history(route, viewApi);
    expect(running.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(running.querySelectorAll('section.viewer li.gate-item')).toHaveLength(0);

    // The new execution's lane gates, journalled before its record, show; the old landing still does not.
    appendFileSync(journal, event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }));
    const gated = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    expect(gateItems(gated).map(([name, status]) => [name, status])).toContainEqual(['unit', 'passed']);
    expect(gated.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');

    // Resumed again and blocked by its lane setup before the builder started: no record was written.
    appendFileSync(journal, event('task_worktree') + JSON.stringify({ at: '2026-12-01T12:31:00.000Z', runId: RUN_ID, taskId: 'R2', type: 'task_blocked', reason: 'setup failed' }) + '\n');
    const blocked = await history(route, viewApi);
    expect(blocked.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
  });

  it('keeps an interrupted execution of attempt 2 unsettled when a later resume completes attempt 1 (20261206-153903:F1.7:1)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const combined = { name: 'combined', ok: false, exitCode: 1 };
    const first = { ...task.attempts[0], attempt: 1, outcome: 'agent_failed', landing: undefined, gates: [] };
    // The first execution's attempt 2 failed at landing; its record differs from the journal's result.
    const landed = { ...task.attempts[0], attempt: 2, outcome: 'gate_failed', landing: 'reverted', gates: [{ ...combined, exitCode: 3, durationMs: 20 }] };
    task.attempts = [first, landed];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, attempt: number, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_worktree', 1) + event('attempt_start', 1) + event('attempt_start', 2) +
      event('landing_gates', 2, { results: [combined] }) + event('landing_reverted', 2, { with: ['R1'] }) + event('task_blocked', 2, { reason: 'landing' }));
    const server = await panel(cwd);
    const viewApi = { ...api, get: async (url: string) => (await server.get(url)).body };
    const route = [RUN_ID, 'R2', '2', 'landing-gates'];
    const before = await history(route, viewApi);
    expect(gateItems(before).map(([name, status, text]) => [name, status, text.includes('exit 3')])).toEqual([['combined', 'failed', true]]);

    // Resumed: attempt 1 fails, attempt 2 starts and is interrupted before it writes a record.
    appendFileSync(journal, event('task_worktree', 1) + event('attempt_start', 1) + event('attempt_start', 2) +
      JSON.stringify({ at: '2026-12-01T12:31:00.000Z', runId: RUN_ID, taskId: 'R2', type: 'task_interrupted' }) + '\n');
    task.attempts.push({ ...first });
    // Resumed again: attempt 1 succeeds. Its completion says nothing about the interrupted attempt 2.
    appendFileSync(journal, event('task_worktree', 1) + event('attempt_start', 1) + event('task_done', 1, { commit: 'def' }));
    task.attempts.push({ ...first, outcome: 'passed' });
    put(cwd, path, JSON.stringify(state));
    const after = await history(route, viewApi);
    // The attempt is shown, with the only record attempt 2 has; its gates are not.
    expect(after.querySelector('.view-head')!.textContent).toContain('Gates failed');
    expect(after.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(after.querySelectorAll('section.viewer li.gate-item')).toHaveLength(0);
  });

  it('reads the journal before the run, so a record saved between the two reads is not taken as the settled one (20261206-153903:F1.7:2)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const combined = { name: 'combined', ok: false, exitCode: 1 };
    const old = { ...task.attempts[0], attempt: 1, outcome: 'gate_failed', landing: 'reverted', gates: [{ ...combined, exitCode: 3, durationMs: 20 }] };
    task.attempts = [old];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    // The earlier execution ended at landing; the resumed one is running.
    appendFileSync(journal, event('task_worktree') + event('attempt_start') +
      event('landing_gates', { results: [combined] }) + event('landing_reverted', { with: ['R1'] }) +
      event('task_worktree') + event('attempt_start') + event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }));
    const server = await panel(cwd);
    // The runner ends the resumed execution between History's two reads:
    // it saves the record, then journals the completion.
    // Requests are served one at a time, in the order History makes them.
    let reads = 0;
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      const body = (await server.get(url)).body;
      if (url.startsWith('/api/journal') || (url.startsWith('/api/runs/') && !url.includes('/artifact'))) reads += 1;
      if (reads === 1 && !url.includes('/artifact')) {
        task.attempts.push({ ...old, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'landing-gates'], viewApi);
    expect(reads).toBe(2);
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(el.querySelectorAll('section.viewer li.gate-item')).toHaveLength(0);
    // The run read after the journal holds the record the runner saved first.
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
  });

  it('rereads both when the resumed execution starts and saves its record between the two reads (20261207-055613:F2.7:1)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const combined = { name: 'combined', ok: false, exitCode: 1 };
    const old = { ...task.attempts[0], attempt: 1, outcome: 'gate_failed', landing: 'reverted', gates: [{ ...combined, exitCode: 3, durationMs: 20 }] };
    task.attempts = [old];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    // Only the earlier execution, which ended at landing, is in the journal.
    appendFileSync(journal, event('task_worktree') + event('attempt_start') +
      event('landing_gates', { results: [combined] }) + event('landing_reverted', { with: ['R1'] }));
    const server = await panel(cwd);
    // After History's first journal read, the attempt is rerun: it starts,
    // saves its record, and journals its completion, all before the run read.
    const urls: string[] = [];
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      const body = (await server.get(url)).body;
      if (!url.includes('/artifact')) urls.push(url);
      if (urls.length === 1 && url.startsWith('/api/journal')) {
        appendFileSync(journal, event('task_worktree') + event('attempt_start'));
        task.attempts.push({ ...old, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(gateItems(el).map(([name, status]) => [name, status])).toContainEqual(['unit', 'passed']);
    // The run was read again after a journal that holds the rerun.
    expect(urls.filter((u) => u.startsWith('/api/journal')).length).toBeGreaterThanOrEqual(2);
  });

  it('rereads both when an earlier execution of the attempt was interrupted before it saved a record (20261207-055613:F2.7:1)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const combined = { name: 'combined', ok: false, exitCode: 1 };
    const old = { ...task.attempts[0], attempt: 1, outcome: 'gate_failed', landing: 'reverted', gates: [{ ...combined, exitCode: 3, durationMs: 20 }] };
    task.attempts = [old];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    // An execution killed before its record, then one that ended at landing.
    appendFileSync(journal, event('task_worktree') + event('attempt_start') +
      event('task_worktree') + event('attempt_start') +
      event('landing_gates', { results: [combined] }) + event('landing_reverted', { with: ['R1'] }));
    const server = await panel(cwd);
    let reads = 0;
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      const body = (await server.get(url)).body;
      if (url.includes('/artifact')) return body;
      reads += 1;
      if (reads === 1) {
        appendFileSync(journal, event('task_worktree') + event('attempt_start'));
        task.attempts.push({ ...old, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(gateItems(el).map(([name, status]) => [name, status])).toContainEqual(['unit', 'passed']);
  });

  it('keeps an interrupted execution unsettled when a serial resume is blocked before its first builder start (20261207-055613:F2.7:2)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    // The first execution's record; its result differs from the journal's, to show which one History uses.
    task.attempts = [{ ...task.attempts[0], attempt: 1, outcome: 'gate_failed', gates: [{ name: 'unit', ok: false, exitCode: 3, output: '', durationMs: 20 }] }];
    put(cwd, path, JSON.stringify(state));
    const line = (type: string, extra = {}) => JSON.stringify({ at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', type, ...extra }) + '\n';
    const route = [RUN_ID, 'R2', '1', 'gates'];
    // Serial: no worktree events. The first execution ended blocked after its builder ran.
    appendFileSync(journal, line('task_start', { title: 'R2' }) + line('attempt_start', { attempt: 1 }) +
      line('gates_done', { attempt: 1, results: [{ name: 'unit', ok: false, exitCode: 1 }] }) + line('task_blocked', { attempt: 1, reason: 'gates' }));
    const server = await panel(cwd);
    const viewApi = { ...api, get: async (url: string) => (await server.get(url)).body };
    const before = await history(route, viewApi);
    expect(gateItems(before).find(([name]) => name === 'unit')?.[2]).toContain('exit 3');

    // Resumed: attempt 1 starts again and is interrupted before it writes a record.
    appendFileSync(journal, line('task_start', { title: 'R2' }) + line('attempt_start', { attempt: 1 }) + line('task_interrupted'));
    // Resumed again: the budget stops the task before attempt 1 starts.
    appendFileSync(journal, line('task_start', { title: 'R2' }) + line('task_blocked', { attempt: 1, reason: 'budget' }));
    const after = await history(route, viewApi);
    expect(gateItems(after).map(([name]) => name)).not.toContain('unit');
    expect(gateItems(after).some(([, , text]) => text.includes('exit 3'))).toBe(false);
  });

  it('shows the record alone when the first journal read shows the stopped execution open and a rerun saves its record before the run read (20261207-072609:F3.5:1)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const base = task.attempts[0];
    // The runner stopped after journalling failed gates, before it saved a record.
    task.attempts = [];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: false, exitCode: 1 }] }));
    const server = await panel(cwd);
    // After History's first journal read, a resume reruns attempt 1: it
    // saves a Passed record, then journals the completion, before the run read.
    const urls: string[] = [];
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      const body = (await server.get(url)).body;
      if (!url.includes('/artifact')) urls.push(url);
      if (urls.length === 1 && url.startsWith('/api/journal')) {
        appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
          event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }));
        task.attempts.push({ ...base, attempt: 1, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    const gates = gateItems(el).map(([name, status]) => [name, status]);
    expect(gates).toContainEqual(['unit', 'passed']);
    // Not the stopped execution's failed gate beside the rerun's outcome.
    expect(gates).not.toContainEqual(['unit', 'failed']);
  });

  it('shows the record alone when the stopped execution journalled failed landing gates and a rerun saves a Passed record before the run read (20261207-072609:F3.5:1)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const base = task.attempts[0];
    // Stopped while its landing gates failed, before it saved a record.
    task.attempts = [];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }) +
      event('landing_gates', { results: [{ name: 'combined', ok: false, exitCode: 1 }] }));
    const server = await panel(cwd);
    const urls: string[] = [];
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      const body = (await server.get(url)).body;
      if (!url.includes('/artifact')) urls.push(url);
      if (urls.length === 1 && url.startsWith('/api/journal')) {
        appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
          event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }));
        task.attempts.push({ ...base, attempt: 1, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'landing-gates'], viewApi);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    // Not the stopped execution's landing failure beside the rerun's outcome.
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(gateItems(el).map(([name, status]) => [name, status])).not.toContainEqual(['combined', 'failed']);
  });

  it("keeps a resumed execution's journalled gates when an earlier execution saved its record and stopped before journalling its end (20261207-082935:F4.3:1)", async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    // The first execution saved its record, then stopped before journalling the end.
    task.attempts = [{ ...task.attempts[0], attempt: 1, outcome: 'gate_failed', landing: undefined, gates: [{ name: 'unit', ok: false, exitCode: 1, output: '', durationMs: 5 }] }];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    // The resume reran attempt 1; its gates passed and it has not saved its record yet.
    appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: false, exitCode: 1 }] }) +
      event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }));
    const server = await panel(cwd);
    const viewApi = { ...api, get: async (url: string) => (await server.get(url)).body };
    const el = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    const gates = gateItems(el).map(([name, status]) => [name, status]);
    expect(gates).toContainEqual(['unit', 'passed']);
    // Not the earlier execution's record in place of the running one's results.
    expect(gates).not.toContainEqual(['unit', 'failed']);
  });

  it('does not show an earlier open execution\'s passed landing gates beside a rerun\'s Passed record that skipped them (20261207-082935:F4.3:2)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const base = task.attempts[0];
    // Stopped after its landing gates passed, before it saved a record.
    task.attempts = [];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }) +
      event('landing_gates', { results: [{ name: 'combined', ok: true, exitCode: 0 }] }));
    const server = await panel(cwd);
    // After History's first journal read, a resume reruns attempt 1 with the
    // same lane gates and no landing rerun, saves Passed, then journals the end.
    const urls: string[] = [];
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      const body = (await server.get(url)).body;
      if (!url.includes('/artifact')) urls.push(url);
      if (urls.length === 1 && url.startsWith('/api/journal')) {
        appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
          event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }));
        task.attempts.push({ ...base, attempt: 1, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    // The rerun never ran the landing check: none is shown for it.
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(gateItems(el).map(([name]) => name)).not.toContain('combined');
  });

  it("does not list an interrupted execution's landing gate log beside a rerun's Passed record that skipped the landing check (20261207-091207:F5.3:2)", async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const base = task.attempts[0];
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    // Stopped after its landing check passed and wrote its log, before it saved a record.
    put(cwd, `.kalfa/runs/${RUN_ID}/artifacts/R2/1/landing-gates/combined.stdout.log`, 'combined: 40 passed\n');
    // A resume reran attempt 1 into the same directory, skipped the landing
    // check, saved a Passed record and journalled its end.
    task.attempts = [{ ...base, attempt: 1, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] }];
    put(cwd, path, JSON.stringify(state));
    appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }) +
      event('landing_gates', { results: [{ name: 'combined', ok: true, exitCode: 0 }] }) +
      event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }) +
      event('task_done', { commit: 'def' }));
    const server = await panel(cwd);
    const viewApi = { ...api, get: async (url: string) => (await server.get(url)).body };
    const el = await history([RUN_ID, 'R2', '1', 'landing-gates'], viewApi);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    // The rerun never ran the landing check: the earlier one's log is not its evidence.
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(gateItems(el).map(([name]) => name)).not.toContain('combined');
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).toContain('gates/');
  });

  it("does not list an earlier open execution's landing gate log when a rerun saves a Passed record between the two reads (20261207-091207:F5.3:2)", async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const base = task.attempts[0];
    // Stopped after its landing gates passed and wrote a log, before it saved a record.
    task.attempts = [];
    put(cwd, path, JSON.stringify(state));
    put(cwd, `.kalfa/runs/${RUN_ID}/artifacts/R2/1/landing-gates/combined.stdout.log`, 'combined: 40 passed\n');
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }) +
      event('landing_gates', { results: [{ name: 'combined', ok: true, exitCode: 0 }] }));
    const server = await panel(cwd);
    // After History's first journal read, a resume reruns attempt 1 with the
    // same lane gates and no landing rerun, saves Passed, then journals the end.
    const urls: string[] = [];
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      const body = (await server.get(url)).body;
      if (!url.includes('/artifact')) urls.push(url);
      if (urls.length === 1 && url.startsWith('/api/journal')) {
        appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
          event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }));
        task.attempts.push({ ...base, attempt: 1, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'landing-gates'], viewApi);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(gateItems(el).map(([name]) => name)).not.toContain('combined');
  });

  it("does not list an earlier execution's landing gate log beside a newer Passed record shown from its record alone (20261207-091207:F5.3:2)", async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const combined = { name: 'combined', ok: false, exitCode: 1 };
    const old = { ...task.attempts[0], attempt: 1, outcome: 'gate_failed', landing: 'reverted', gates: [{ ...combined, exitCode: 3, durationMs: 20 }] };
    task.attempts = [old];
    put(cwd, path, JSON.stringify(state));
    put(cwd, `.kalfa/runs/${RUN_ID}/artifacts/R2/1/landing-gates/combined.stderr.log`, 'combined: 1 failed\n');
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    // Only the earlier execution, which failed its landing check, is in the journal.
    appendFileSync(journal, event('task_worktree') + event('attempt_start') +
      event('landing_gates', { results: [combined] }) + event('landing_reverted', { with: ['R1'] }));
    const server = await panel(cwd);
    // A rerun saves a Passed record between the two reads; then the journal
    // cannot be read again, so the attempt is shown from its record alone.
    let journalReads = 0;
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      if (url.startsWith('/api/journal')) {
        journalReads += 1;
        if (journalReads > 1) throw Object.assign(new Error('HTTP 500'), { status: 500 });
      }
      const body = (await server.get(url)).body;
      if (journalReads === 1 && url.startsWith('/api/journal')) {
        appendFileSync(journal, event('task_worktree') + event('attempt_start'));
        task.attempts.push({ ...old, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    expect(journalReads).toBe(2);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(gateItems(el).map(([name, status]) => [name, status])).toContainEqual(['unit', 'passed']);
  });

  it("keeps a resumed execution's journalled gates while another task's records never agree with a busy journal (20261207-091207:F5.3:1)", async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const base = state.tasks.R2.attempts[0];
    // R2: the first execution saved a failed record and stopped before
    // journalling its end; the resume reran attempt 1 and its gates passed.
    state.tasks.R2.attempts = [{ ...base, attempt: 1, outcome: 'gate_failed', landing: undefined, gates: [{ name: 'unit', ok: false, exitCode: 1, output: '', durationMs: 5 }] }];
    // R1: two saved records of attempt 1 against one journalled end, for good.
    state.tasks.R1 = {
      ...(state.tasks.R1 ?? {}),
      id: 'R1',
      status: 'done',
      costUsd: 0,
      durationMs: 0,
      attempts: [
        { ...base, attempt: 1, outcome: 'gate_failed', landing: undefined, gates: [] },
        { ...base, attempt: 1, outcome: 'passed', landing: undefined, gates: [] },
      ],
    };
    put(cwd, path, JSON.stringify(state));
    const event = (taskId: string, type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId, attempt: 1, type, ...extra,
    }) + '\n';
    const r1 = (type: string, extra = {}) => event('R1', type, extra);
    const r2 = (type: string, extra = {}) => event('R2', type, extra);
    appendFileSync(journal, r1('task_start') + r1('task_worktree') + r1('attempt_start') +
      r1('task_start') + r1('task_worktree') + r1('attempt_start') + r1('task_done', { commit: 'abc' }) +
      r2('task_start') + r2('task_worktree') + r2('attempt_start') +
      r2('gates_done', { results: [{ name: 'unit', ok: false, exitCode: 1 }] }) +
      r2('task_start') + r2('task_worktree') + r2('attempt_start') +
      r2('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }));
    const server = await panel(cwd);
    // Unrelated work keeps the journal moving between every two reads.
    let journalReads = 0;
    const viewApi = {
      ...api,
      get: async (url: string) => {
        const body = (await server.get(url)).body;
        if (url.startsWith('/api/journal')) {
          journalReads += 1;
          appendFileSync(journal, JSON.stringify({ at: '2026-12-01T12:31:00.000Z', runId: RUN_ID, type: 'setup_finished', command: 'npm ci', index: journalReads, ok: true, exitCode: 0, durationMs: 1 }) + '\n');
        }
        return body;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    // The rereads ran out on R1's mismatch.
    expect(journalReads).toBeGreaterThan(2);
    const gates = gateItems(el).map(([name, status]) => [name, status]);
    expect(gates).toContainEqual(['unit', 'passed']);
    // Not the earlier execution's record in place of the running one's results.
    expect(gates).not.toContainEqual(['unit', 'failed']);
  });

  it('keeps the landing gates of an execution that saved its Passed record and has not journalled its end (20261207-082935:F4.3:2)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    task.attempts = [{ ...task.attempts[0], attempt: 1, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] }];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }) +
      event('landing_gates', { results: [{ name: 'combined', ok: true, exitCode: 0 }] }));
    const server = await panel(cwd);
    const viewApi = { ...api, get: async (url: string) => (await server.get(url)).body };
    const el = await history([RUN_ID, 'R2', '1', 'landing-gates'], viewApi);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    expect(gateItems(el).map(([name, status]) => [name, status])).toContainEqual(['combined', 'passed']);
  });

  it('omits the stale journal results for an attempt when the journal reread fails after a newer record (20261207-072609:F3.5:2)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const combined = { name: 'combined', ok: false, exitCode: 1 };
    const old = { ...task.attempts[0], attempt: 1, outcome: 'gate_failed', landing: 'reverted', gates: [{ ...combined, exitCode: 3, durationMs: 20 }] };
    task.attempts = [old];
    put(cwd, path, JSON.stringify(state));
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    // Only the earlier execution, which ended at landing, is in the journal.
    appendFileSync(journal, event('task_worktree') + event('attempt_start') +
      event('landing_gates', { results: [combined] }) + event('landing_reverted', { with: ['R1'] }));
    const server = await panel(cwd);
    // A rerun saves a Passed record between the two reads; then the journal
    // cannot be read again.
    let journalReads = 0;
    let queue: Promise<unknown> = Promise.resolve();
    const serve = async (url: string) => {
      if (url.startsWith('/api/journal')) {
        journalReads += 1;
        if (journalReads > 1) throw Object.assign(new Error('HTTP 500'), { status: 500 });
      }
      const body = (await server.get(url)).body;
      if (journalReads === 1 && url.startsWith('/api/journal')) {
        appendFileSync(journal, event('task_worktree') + event('attempt_start'));
        task.attempts.push({ ...old, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] });
        put(cwd, path, JSON.stringify(state));
        appendFileSync(journal, event('task_done', { commit: 'def' }));
      }
      return body;
    };
    const viewApi = {
      ...api,
      get: (url: string) => {
        const next = queue.then(() => serve(url));
        queue = next.catch(() => undefined);
        return next;
      },
    };
    const el = await history([RUN_ID, 'R2', '1', 'gates'], viewApi);
    expect(journalReads).toBe(2);
    expect(el.querySelector('.view-head')!.textContent).toContain('Passed');
    // Not the earlier execution's landing failure beside the newer outcome.
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).not.toContain('landing-gates/');
    expect(gateItems(el).map(([name, status]) => [name, status])).toContainEqual(['unit', 'passed']);
  });

  it('lists the landing gate log an execution killed during its landing check cited, and not an earlier one it did not (20261207-095021:F6.2:1)', async () => {
    const { cwd, journal } = fabricate();
    const path = '.kalfa/state.json';
    const state = JSON.parse(readFileSync(join(cwd, path), 'utf8'));
    const task = state.tasks.R2;
    const base = task.attempts[0];
    // An earlier execution of attempt 1 saved a record before it stopped.
    task.attempts = [{ ...base, attempt: 1, outcome: 'passed', landing: undefined, gates: [{ name: 'unit', ok: true, exitCode: 0, output: '', durationMs: 5 }] }];
    put(cwd, path, JSON.stringify(state));
    const dir = `.kalfa/runs/${RUN_ID}/artifacts/R2/1/landing-gates`;
    // The earlier execution's landing log, which the latest execution does not cite.
    put(cwd, `${dir}/combined.stdout.log`, 'combined: 40 passed\n');
    // The latest execution's landing check wrote its log before the runner was killed.
    put(cwd, `${dir}/test.stdout.log`, 'test: 3 of 12 run\n');
    const event = (type: string, extra = {}) => JSON.stringify({
      at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, taskId: 'R2', attempt: 1, type, ...extra,
    }) + '\n';
    appendFileSync(journal, event('task_start') + event('task_worktree') + event('attempt_start') +
      event('gates_done', { results: [{ name: 'unit', ok: true, exitCode: 0 }] }) +
      event('phase', { phase: 'landing' }) +
      event('command_started', { phase: 'gate', name: 'test', command: 'npm test', stdoutPath: `${dir}/test.stdout.log`, stderrPath: `${dir}/test.stderr.log` }));
    const server = await panel(cwd);
    const viewApi = { ...api, get: async (url: string) => (await server.get(url)).body };
    const el = await history([RUN_ID, 'R2', '1', 'landing-gates'], viewApi);
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).toContain('landing-gates/');
    const names = gateItems(el).map(([name]) => name);
    expect(names).toContain('test');
    expect(names).not.toContain('combined');
    // Its result was never journalled: the log is listed, with no result.
    expect(el.querySelector('section.viewer')!.textContent).toContain('landing-gates/test.stdout.log');
  });

  it('shows pathless task setup results on the recorded attempt with no artifacts', async () => {
    const setup = await history([RUN_ID, 'R5', '5', 'setup']);
    expect(gateItems(setup).map(([name, status]) => [name, status])).toEqual([['setup-1', 'passed']]);
    expect(setup.textContent).toContain('It printed nothing.');
  });

  it('keeps valid gate results and streams visible when a journal result is malformed', async () => {
    const lane = await history([RUN_ID, 'R5', '6', 'gates/build.stdout.log']);
    expect(gateItems(lane).map(([name, status]) => [name, status])).toEqual([['lint', 'passed'], ['build', 'pending']]);
    await vi.waitFor(() => expect(lane.querySelector('section.viewer')!.textContent).toContain('build output without a result'));
  });
});

describe('History evidence links (P5:3)', () => {
  it('links a cited stderr log to that stream, and following the link shows its output', async () => {
    const decision = await history([RUN_ID, 'R5', '1', 'decision.json']);
    const hrefs = decision.querySelectorAll('ul.evidence-list a').map((a) => a.getAttribute('href')!);
    expect(hrefs).toEqual([`#/history/${RUN_ID}/R5/1/${encodeURIComponent('landing-gates/unit_tests.stdout.log')}`, `#/history/${RUN_ID}/R5/1/${encodeURIComponent('landing-gates/unit_tests.stderr.log')}`]);
    const route = parseRoute(hrefs[1]);
    expect(route.view).toBe('history');
    const el = await history(route.segments);
    const open = el.querySelectorAll('section.viewer details').filter((d) => d.open);
    expect(open).toHaveLength(1);
    expect(open[0]!.textContent).toContain('stderr');
    await vi.waitFor(() => expect(open[0]!.textContent).toContain('expected 3, got -1 after landing'));
  });
});

describe('History silent gates (P5:4)', () => {
  it('lists a Gates entry for an attempt whose gates wrote no output, with their results', async () => {
    const el = await history([RUN_ID, 'R5', '2']);
    expect(el.querySelectorAll('table.artifact-table a').map((a) => a.textContent)).toContain('gates/');
    const gates = await history([RUN_ID, 'R5', '2', 'gates']);
    expect(gateItems(gates).map(([n, s, t]) => [n, s, t.includes('It printed nothing.')])).toEqual([['lint', 'passed', true]]);
  });
});

describe('Review findings as the writer writes them (P5:5, P5:6)', () => {
  it('shows a refuted finding once, under Discarded, and keeps it out of the severity counts', async () => {
    const el = await history([RUN_ID, 'R5', '2', 'review.findings.json']);
    expect(el.querySelectorAll('section.viewer h3').map((h) => h.textContent)).toEqual(['Blockers · 1', 'Major · 1']);
    expect(el.textContent).toContain('Discarded by the claim check · 1');
    expect(el.textContent.split('README is claimed changed.')).toHaveLength(2);
  });

  it("shows the reviewer's claim and Kalfa's check as separate fields", async () => {
    const el = await history([RUN_ID, 'R5', '2', 'review.findings.json']);
    const sign = el.querySelectorAll('li.finding').find((f) => f.textContent.includes('add returns the wrong sign.'))!;
    expect(sign.querySelector('.finding-claim')!.textContent).toBe('claim file_changed');
    expect(sign.querySelector('.finding-check')!.textContent).toBe('check supported');
    const other = el.querySelectorAll('li.finding').find((f) => f.textContent.includes('Negative numbers are untested.'))!;
    expect(other.querySelector('.finding-claim')!.textContent).toBe('claim other');
    expect(other.querySelector('.finding-check')!.textContent).toBe('check unverifiable');
  });
});

describe('Long tool transcripts (P5:7)', () => {
  it('keeps every entry reachable: the next page is added on request and its rows open', async () => {
    const el = await history([RUN_ID, 'R5', '2', 'builder.tools.jsonl']);
    const more = el.querySelector('section.viewer button')!;
    expect(more.textContent).toBe(`Show ${TOOL_ROWS - 2000} more`);
    await more.dispatch('click');
    const rows = el.querySelectorAll('ol.tool-list li');
    expect(rows).toHaveLength(TOOL_ROWS);
    expect(more.hidden).toBe(true);
    const last = rows[TOOL_ROWS - 1]!.querySelector('details')!;
    expect(last.textContent).toContain(`step ${TOOL_ROWS}`);
    last.open = true;
    await last.dispatch('toggle');
    expect(last.querySelector('pre')!.textContent).toContain(`"detail": "step ${TOOL_ROWS}"`);
  });
});

describe('Markdown inline syntax across a soft line break (P5:8)', () => {
  it('renders the literal backslash in a multiline code span in a History report', async () => {
    const report = await history([RUN_ID, 'R5', '6', 'builder.report.md']);
    await vi.waitFor(() => expect(report.querySelector('section.viewer code')!.textContent).toBe('a\\ b'));
  });

  it('parses emphasis, code and links that span lines of one paragraph, keeping hard breaks', () => {
    const tree: Any = parseMarkdown('A **bold phrase\ncontinues here**.\nSee `some\ncode` and [a\nlink](https://example.invalid/x).');
    expect(tree.children).toHaveLength(1);
    const para = tree.children[0].children;
    expect(para[0]).toEqual({ type: 'text', value: 'A ' });
    expect(para[1]).toEqual({ type: 'strong', children: [{ type: 'text', value: 'bold phrase\ncontinues here' }] });
    expect(para).toContainEqual({ type: 'code', value: 'some code' });
    expect(para).toContainEqual({ type: 'link', href: 'https://example.invalid/x', kind: 'external', children: [{ type: 'text', value: 'a\nlink' }] });
    const hard: Any = parseMarkdown('*one  \ntwo* and `a\\\nb`');
    expect(hard.children[0].children).toEqual([
      { type: 'emphasis', children: [{ type: 'text', value: 'one' }, { type: 'break' }, { type: 'text', value: 'two' }] },
      { type: 'text', value: ' and ' },
      { type: 'code', value: 'a\\ b' },
    ]);
    // A line break is whitespace: it ends a link destination and cannot open emphasis.
    const title: Any = parseMarkdown('[a](https://example.invalid/y\n"Title")');
    expect(title.children[0].children).toEqual([{ type: 'link', href: 'https://example.invalid/y', kind: 'external', children: [{ type: 'text', value: 'a' }] }]);
    expect(parseMarkdown('a **  \nb**').children[0].children.some((n: Any) => n.type === 'strong')).toBe(false);
  });
});
