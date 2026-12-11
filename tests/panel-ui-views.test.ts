import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { readFileSync, readdirSync } from 'node:fs';
import { join, relative, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { installDom, type StubElement } from './panel-dom-stub.js';
import { cleanup, fabricate, panel, put, temp, RUN_ID, PARENT_ID, type Panel } from './panel-repo.js';

/**
 * The reading views (docs/PANEL.md, P5) rendered for real: each view module
 * runs against a minimal DOM and a panel serving a fabricated repository,
 * and the tree it builds is searched for what the operator should see.
 */

const ATTEMPT = fileURLToPath(new URL('./fixtures/panel/attempt/', import.meta.url));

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

async function view(name: string, segments: string[] = []): Promise<StubElement> {
  const mod = await import(`../internal/panelui/ui/js/views/${name}.js`);
  const store = { state: { overview } };
  const v = mod.render({ api, store, segments, navigate: () => {} });
  await settle(v.el);
  expect(v.el.querySelectorAll('.state--error').map((e: StubElement) => e.textContent), name).toEqual([]);
  return v.el;
}

beforeAll(async () => {
  const { cwd } = fabricate();
  const walk = (dir: string): string[] => readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? walk(join(dir, e.name)) : [join(dir, e.name)]));
  for (const file of walk(ATTEMPT)) {
    put(cwd, `.kalfa/runs/${RUN_ID}/artifacts/R1/2/${relative(ATTEMPT, file).split(sep).join('/')}`, readFileSync(file));
  }
  p = await panel(cwd);
  overview = (await p.get('/api/overview')).body;
});

afterAll(cleanup);

describe('History', () => {
  it('lists every run, newest first, with the follow-up linked to its parent', async () => {
    const el = await view('history');
    const rows = el.querySelectorAll('tbody tr');
    expect(rows.map((r) => r.getAttribute('data-key') ?? r.dataset['key'])).toEqual([RUN_ID, PARENT_ID]);
    expect(rows[0]!.textContent).toContain('Ship the thing');
    expect(rows[0]!.querySelectorAll('a').map((a) => a.getAttribute('href'))).toContain(`#/history/${PARENT_ID}`);
  });

  it('opens a run to its tasks on the route line, with links to each attempt', async () => {
    const el = await view('history', [RUN_ID]);
    expect(el.querySelector('table.board')).not.toBeNull();
    const hrefs = el.querySelectorAll('a').map((a) => a.getAttribute('href'));
    expect(hrefs).toContain(`#/history/${RUN_ID}/R1/2`);
    expect(hrefs).toContain(`#/history/${RUN_ID}/R2/1`);
    expect(el.textContent).toContain('setup/setup.log');
  });

  it('shows a diff with its files, counts, gutter signs and line numbers', async () => {
    const el = await view('history', [RUN_ID, 'R1', '2', 'diff.patch']);
    expect(el.textContent).toContain('4 files changed');
    expect(el.textContent).toContain('docs/old name.md → docs/new name.md');
    const added = el.querySelectorAll('tr.diff-line--add');
    expect(added.length).toBeGreaterThan(0);
    expect(added[0]!.querySelector('td.diff-sign')!.textContent).toBe('+');
    expect(el.querySelectorAll('tr.diff-line--del')[0]!.querySelector('td.diff-sign')!.textContent).toBe('−');
    expect(el.textContent).toContain('No newline at end of file');
  });

  it('renders the builder report as markdown, with unsafe links as text and raw HTML as text', async () => {
    const el = await view('history', [RUN_ID, 'R1', '2', 'builder.report.md']);
    const prose = el.querySelector('div.prose')!;
    expect(prose.querySelector('h2')!.textContent).toBe('Report: fix add');
    expect(prose.querySelector('table')).not.toBeNull();
    expect(prose.querySelector('blockquote')).not.toBeNull();
    expect(prose.querySelectorAll('script')).toEqual([]);
    expect(prose.textContent).toContain("<script>alert('x')</script>");
    const links = prose.querySelectorAll('a');
    expect(links.map((a) => a.getAttribute('href'))).toEqual(['https://example.invalid/issues/1']);
    expect(links[0]!.getAttribute('rel')).toBe('noopener noreferrer');
    expect(links[0]!.getAttribute('target')).toBe('_blank');
    expect(prose.textContent).toContain('[bad link](javascript:alert(1))');
  });

  it('lists tool calls one per row, and gives each row its JSON when opened', async () => {
    const el = await view('history', [RUN_ID, 'R1', '2', 'builder.tools.jsonl']);
    const rows = el.querySelectorAll('ol.tool-list li');
    expect(rows).toHaveLength(5);
    expect(rows[2]!.textContent).toContain('npm test');
    const d = rows[2]!.querySelector('details')!;
    d.open = true;
    await d.dispatch('toggle');
    expect(d.querySelector('pre')!.textContent).toContain('"detail": "npm test"');
  });

  it('groups review findings by severity and shows a decision with links to its evidence', async () => {
    const findings = await view('history', [RUN_ID, 'R1', '2', 'review.findings.json']);
    expect(findings.querySelectorAll('h3').map((h) => h.textContent)).toEqual(['Blockers · 1', 'Major · 1', 'Minor · 1']);
    expect(findings.textContent).toContain('Drop the comment.');
    const decision = await view('history', [RUN_ID, 'R1', '2', 'decision.json']);
    expect(decision.textContent).toContain('Retry the task');
    expect(decision.textContent).toContain('unit tests');
    expect(decision.querySelectorAll('a').map((a) => a.getAttribute('href'))).toContain(`#/history/${RUN_ID}/R1/2/gates`);
  });

  it('shows each gate with its output, fetched when opened', async () => {
    const el = await view('history', [RUN_ID, 'R1', '2', 'gates']);
    const gates = el.querySelectorAll('li.gate-item');
    expect(gates.map((g) => g.querySelector('strong')!.textContent)).toEqual(['typecheck', 'unit_tests']);
    const stderr = gates[1]!.querySelectorAll('details')[1]!;
    stderr.open = true;
    await stderr.dispatch('toggle');
    expect(stderr.textContent).toContain('expected 3, got -1');
  });

  it('opens the first artifact when the link names none, and says when an attempt does not exist', async () => {
    const el = await view('history', [RUN_ID, 'R1', '2']);
    expect(el.querySelector('section.viewer')!.textContent).toContain('decision.json');
    const missing = await view('history', [RUN_ID, 'R9', '1']);
    expect(missing.textContent).toContain('No such attempt');
  });
});

describe('Plan, Findings, Documents, Doctor, Config', () => {
  it('Plan shows the goal, waves and every task in execution order', async () => {
    const el = await view('plan');
    expect(el.querySelector('h1')!.textContent).toBe('Ship the thing');
    expect(el.querySelectorAll('li.plan-task').map((t) => t.id)).toEqual(['task-R1', 'task-R2', 'task-R5']);
    expect(el.textContent).toContain('Waves');
    expect(el.textContent).toContain('a works');
  });

  it('Findings shows the ledger and narrows it with the status filter', async () => {
    const el = await view('findings');
    expect(el.querySelector('tbody')!.querySelectorAll('tr').map((r) => r.dataset['key'])).toEqual(['f1']);
    const status = el.querySelector('select')!;
    status.value = 'fixed';
    await status.dispatch('change');
    expect(el.textContent).toContain('Nothing matches');
    expect(el.querySelectorAll('a').map((a) => a.getAttribute('href'))).toContain('#/documents/repo/docs%2Freview%2Fround-1.md');
  });

  it('Documents lists the decision records and renders the selected document', async () => {
    const el = await view('documents', ['repo', 'docs/adr/0001-use-a-thing.md']);
    expect(el.textContent).toContain('0001 Use a thing');
    expect(el.querySelector('article.doc-reader h2')!.textContent).toBe('0001. Use a thing');
    expect(el.querySelectorAll('a').filter((a) => a.getAttribute('aria-current') === 'page').map((a) => a.getAttribute('href'))).toEqual(['#/documents/repo/docs%2Fadr%2F0001-use-a-thing.md']);
  });

  it('Doctor puts the verdict first and lists every check', async () => {
    const el = await view('doctor');
    expect(el.querySelector('header .badge')).not.toBeNull();
    expect(el.textContent).toContain('Every check');
    expect(el.querySelectorAll('tbody tr').length).toBeGreaterThan(3);
  });

  it('Config groups the configuration and keeps the raw YAML and the contract under disclosures', async () => {
    const el = await view('config');
    const heads = el.querySelectorAll('h2').map((h) => h.textContent);
    expect(heads).toEqual(['Agents', 'Gates', 'Policy', 'Observability', 'Notify', 'Isolation', 'Pricing', 'Raw kalfa.yaml', 'Autonomy contract']);
    const denied = el.querySelectorAll('details').find((d) => d.textContent.startsWith('Denied commands'));
    expect(denied?.open).toBe(false);
  });
});

describe('Queue', () => {
  const QUEUE_ID = '20261207-110000';
  const CHAIN = '20261207-110500';

  /** The Queue view rendered against its own repository, through the real panel. */
  async function queueView(cwd: string): Promise<StubElement> {
    const q = await panel(cwd);
    const local = {
      async get(path: string) {
        const res = await q.get(path);
        if (res.status >= 400) throw Object.assign(new Error(res.body?.error?.message ?? `HTTP ${res.status}`), { status: res.status });
        return res.body;
      },
      post: api.post,
    };
    const mod = await import('../internal/panelui/ui/js/views/queue.js');
    const v = mod.render({ api: local, store: { state: {} }, segments: [], navigate: () => {} });
    await settle(v.el);
    return v.el;
  }

  it('lists each goal with its status pill, branch, cost and a link to its chain report', async () => {
    const cwd = temp('kalfa-panel-queue-view-');
    put(cwd, `.kalfa/queue/${QUEUE_ID}.json`, JSON.stringify({
      version: 1, queueId: QUEUE_ID, startedAt: '2026-12-07T11:00:00Z', baseSha: 'a'.repeat(40), baseBranch: 'main',
      costUsd: 1.75, endReason: 'no_pending', finalBranch: 'kalfa/20261207-111500',
      goals: [
        { id: 'G1', goal: 'Add a dark theme', status: 'done', chainId: CHAIN, finalBranch: 'kalfa/20261207-111500', endReason: 'converged', costUsd: 1.5 },
        { id: 'G2', goal: 'Fix the login bug', status: 'failed', reason: 'the plan did not validate', costUsd: 0.25 },
      ],
    }));
    put(cwd, `.kalfa/auto/${CHAIN}.json`, JSON.stringify({ chainId: CHAIN, startedAt: '2026-12-07T11:05:00Z', phase: 'ended', endReason: 'converged', runs: [{ runId: CHAIN }] }));
    put(cwd, `.kalfa/auto/${CHAIN}/REPORT.md`, '# Converged\n');
    put(cwd, 'kalfa.queue.json', JSON.stringify({ version: 1, goals: [
      { id: 'G1', goal: 'Add a dark theme', status: 'pending' },
      { id: 'G3', goal: 'Write the docs', status: 'pending' },
    ] }));
    const el = await queueView(cwd);
    expect(el.querySelectorAll('.state--error')).toEqual([]);
    const rows = el.querySelectorAll('tbody tr');
    // The queue's goals, then the file's goal the queue does not hold yet.
    expect(rows.map((r) => r.dataset['key'])).toEqual(['G1', 'G2', 'G3']);
    expect(rows[2]!.textContent).toContain('Write the docs');
    expect(rows[2]!.querySelector('.badge')!.dataset['status']).toBe('pending');
    expect(rows[0]!.textContent).toContain('Add a dark theme');
    expect(rows[0]!.textContent).toContain('kalfa/20261207-111500');
    expect(rows[0]!.textContent).toContain('$1.50');
    expect(rows[0]!.querySelector('.badge')!.dataset['status']).toBe('done');
    expect(rows[0]!.querySelectorAll('a').map((a) => a.getAttribute('href'))).toEqual([`#/documents/auto/${CHAIN}`]);
    expect(rows[1]!.querySelector('.badge')!.dataset['status']).toBe('failed');
    expect(rows[1]!.textContent).toContain('the plan did not validate');
    expect(rows[1]!.textContent).toContain('$0.25');
    expect(rows[1]!.querySelectorAll('a')).toEqual([]);
    expect(el.textContent).toContain('Finished: no pending goals left');
    expect(el.textContent).toContain('$1.75');
  });

  it('shows an empty state that links to queue-add in Commands when no queue has run', async () => {
    const el = await queueView(temp('kalfa-panel-queue-view-'));
    const empty = el.querySelector('.state--empty');
    expect(empty).not.toBeNull();
    expect(empty!.textContent).toContain('No queue has run');
    expect(empty!.querySelectorAll('a').map((a) => a.getAttribute('href'))).toEqual(['#/commands/queue-add']);
    expect(el.querySelectorAll('tbody tr')).toEqual([]);
  });
});
