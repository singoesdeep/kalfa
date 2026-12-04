import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createDataRoutes, type DataDeps } from '../src/panel/data.js';
import { createPanelServer, type PanelServer } from '../src/panel/server.js';
import { raw } from './panel-http.js';

/**
 * Temp repositories and panel servers for the read-API tests. Everything is
 * created under the OS temp dir and removed by `cleanup()`; nothing here
 * touches a real `.kalfa/`.
 */

const FIXTURE = fileURLToPath(new URL('./fixtures/state/interrupted-run.state.json', import.meta.url));
export const RUN_ID = '20261201-152808';
export const PARENT_ID = '20261130-090000';

const temps: string[] = [];
const servers: PanelServer[] = [];

export function temp(prefix: string): string {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  temps.push(dir);
  return dir;
}

export async function cleanup(): Promise<void> {
  for (const s of servers.splice(0)) await s.close();
  for (const dir of temps.splice(0)) rmSync(dir, { recursive: true, force: true });
}

export function put(root: string, rel: string, content: string | Buffer): string {
  const path = join(root, ...rel.split('/'));
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
  return path;
}

export function gitRepo(opts: { commit?: boolean } = {}): string {
  const dir = temp('kalfa-panel-data-');
  const g = (...args: string[]): void => void execFileSync('git', args, { cwd: dir, stdio: 'ignore' });
  g('init', '-q');
  if (opts.commit) {
    g('config', 'user.email', 'panel@test.invalid');
    g('config', 'user.name', 'panel test');
    g('config', 'commit.gpgsign', 'false');
    put(dir, 'README.md', '# repo\n');
    g('add', 'README.md');
    g('commit', '-q', '-m', 'initial');
  }
  return dir;
}

export const PLAN = {
  version: 1,
  goal: 'Ship the thing',
  tasks: [
    { id: 'R1', title: 'First', details: 'd1', files: ['a.ts'], acceptance: ['a works'] },
    { id: 'R2', title: 'Second', deps: ['R1'], files: ['b.ts'] },
    { id: 'R5', title: 'Fifth', deps: ['R1'] },
  ],
};

export const CONFIG = 'agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n  parallel: 2\n';

export interface Fabricated {
  cwd: string;
  worktree: string;
  journal: string;
}

/**
 * A repository a real interrupted run left behind: the fixture's state (its
 * foreign worktree path pointed at a temp dir), a lock, a journal, artifacts,
 * an ancestor run's kept state, a plan, a config, a ledger and documents.
 */
export function fabricate(): Fabricated {
  const cwd = gitRepo({ commit: true });
  const worktree = temp('kalfa-panel-wt-');

  const state = JSON.parse(readFileSync(FIXTURE, 'utf8')) as Record<string, unknown>;
  state['worktree'] = worktree;
  state['parentRunId'] = PARENT_ID;
  put(cwd, '.kalfa/state.json', JSON.stringify(state, null, 2));
  put(cwd, '.kalfa/run.lock', JSON.stringify({ pid: 999999, runId: RUN_ID, startedAt: '2026-12-01T12:28:08.421Z', command: 'kalfa run --secret-flag' }));

  const journal = put(
    cwd,
    '.kalfa/journal.jsonl',
    [
      { at: '2026-11-30T09:00:00.000Z', runId: PARENT_ID, type: 'run_start', total: 1, goal: 'The parent goal' },
      { at: '2026-11-30T10:00:00.000Z', runId: PARENT_ID, type: 'run_end', costUsd: 1.5 },
      { at: '2026-12-01T12:28:09.000Z', runId: RUN_ID, type: 'run_start', total: 3, goal: 'Ship the thing', branch: 'kalfa/x' },
      { at: '2026-12-01T12:29:00.000Z', runId: RUN_ID, type: 'task_done', taskId: 'R2', attempt: 1, commit: 'abcdef0123456789' },
    ]
      .map((e) => JSON.stringify(e))
      .join('\n') + '\n',
  );

  const run = `.kalfa/runs/${RUN_ID}`;
  put(cwd, `${run}/artifacts/R2/1/diff.patch`, 'diff --git a/b.ts b/b.ts\n+added\n');
  put(cwd, `${run}/artifacts/R2/1/builder.report.md`, '# report\n');
  put(cwd, `${run}/artifacts/R2/1/review.findings.json`, '[]\n');
  put(cwd, `${run}/artifacts/R2/1/decision.json`, '{}\n');
  put(cwd, `${run}/artifacts/R2/1/builder.tools.jsonl`, '{}\n');
  put(cwd, `${run}/artifacts/R2/1/gates/typecheck.stdout.log`, 'ok\n');
  put(cwd, `${run}/artifacts/R1/1/builder.stdout.log`, 'started\n');
  put(cwd, `${run}/setup/setup.log`, 'npm ci\n');

  put(
    cwd,
    `.kalfa/runs/${PARENT_ID}/state.json`,
    JSON.stringify({
      schemaVersion: 2,
      runId: PARENT_ID,
      startedAt: '2026-11-30T09:00:00.000Z',
      finishedAt: '2026-11-30T10:00:00.000Z',
      planPath: 'kalfa.plan.json',
      branch: 'kalfa/parent',
      tasks: { P1: { id: 'P1', status: 'done', attempts: [], costUsd: 1.5, durationMs: 10 } },
    }),
  );

  put(cwd, 'kalfa.plan.json', JSON.stringify(PLAN, null, 2));
  put(cwd, 'kalfa.yaml', CONFIG);
  put(
    cwd,
    'kalfa.findings.json',
    JSON.stringify({
      version: 1,
      findings: [
        { id: 'f1', round: 1, runId: PARENT_ID, task: 'P1', severity: 'major', file: 'a.ts', line: 3, message: 'm', status: 'open' },
      ],
    }),
  );
  put(cwd, 'docs/adr/0001-use-a-thing.md', '# 0001. Use a thing\n\n- **Status:** accepted\n- **Task:** P1\n');
  put(cwd, 'docs/adr/README.md', '# index\n');
  put(cwd, 'docs/SPEC.md', '# spec\n');
  put(cwd, 'docs/review/round-1.md', '# round 1\n');
  put(cwd, '.env', 'SECRET=1\n');
  put(worktree, 'TASKS.md', '# tasks\n');
  put(worktree, 'BLOCKED.md', '# blocked\n');
  put(worktree, 'docs/adr/0002-worktree-thing.md', '# 0002. Worktree thing\n\n- **Status:** accepted\n');
  return { cwd, worktree, journal };
}

export interface Panel {
  server: PanelServer;
  port: number;
  get(path: string): Promise<{ status: number; body: any; text: string; headers: Record<string, unknown> }>;
}

/** A panel on port 0 with the data routes only, the doctor probe stubbed and no pid considered alive. */
export async function panel(cwd: string, deps: DataDeps = {}): Promise<Panel> {
  const server = createPanelServer({
    cwd,
    port: 0,
    routes: (ctx) =>
      createDataRoutes(ctx, {
        probe: async () => ({ found: false, error: 'stubbed' }),
        isAlive: () => false,
        ...deps,
      }),
  });
  servers.push(server);
  const port = await server.listen();
  return {
    server,
    port,
    async get(path) {
      const res = await raw(port, path, { headers: { 'x-kalfa-token': server.token } });
      let body: unknown;
      try {
        body = JSON.parse(res.body);
      } catch {
        body = undefined;
      }
      return { status: res.status, body, text: res.body, headers: res.headers };
    },
  };
}
