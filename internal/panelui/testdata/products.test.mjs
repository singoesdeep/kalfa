// How the page shows a task that makes a product instead of code: the Run and
// History views rendered for real, against a scripted API.

import test, { afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { StubElement } from './dom.mjs';

const { buildRunModel } = await import('./js/lib/board.js');
const { createApi } = await import('./js/api.js');
const runView = await import('./js/views/run.js');
const historyView = await import('./js/views/history.js');

const RUN = '20261225-100000';
const LABEL = 'reviewed, not tested';
const HOSTILE = '<img src=x onerror=alert(1)>';

// Blob URLs, counted: which are live, and what type each was made with.
const live = new Map();
let made = 0;
URL.createObjectURL = (blob) => {
  made += 1;
  live.set(`blob:${made}`, blob);
  return `blob:${made}`;
};
URL.revokeObjectURL = (url) => live.delete(url);

// A view keeps a timer, which would keep node running after a failed test.
const views = [];
afterEach(() => {
  while (views.length) views.pop().destroy();
});

const settle = async () => {
  for (let i = 0; i < 5; i += 1) await new Promise((r) => setTimeout(r, 0));
};

const attempt = (extra = {}) => ({ attempt: 1, outcome: 'passed', durationMs: 5, agentCostUsd: 0, reviewCostUsd: 0, ...extra });
const buildTask = { id: 'T1', title: 'Code', deps: [], files: [], acceptance: ['it compiles'], record: { id: 'T1', status: 'done', commit: 'a'.repeat(40), attempts: [attempt()] } };
const assetTask = (record) => ({ id: 'T2', title: 'Icon', kind: 'asset', output: 'assets/', criteria: ['is round', 'is blue', 'is sharp'], deps: [], files: [], acceptance: [], record });
const doneRecord = (extra = {}) => ({
  id: 'T2', status: 'done', commit: 'b'.repeat(40), kind: 'asset', checked: LABEL, attempts: [attempt({ producer: 'codex' })],
  criteria: [
    { criterion: 'is round', verdict: 'met', saw: HOSTILE, files: ['assets/icon.png'] },
    { criterion: 'is blue', verdict: 'not met', saw: 'it is red', files: [] },
    { criterion: 'is sharp', verdict: 'cannot tell', saw: 'too small', files: [] },
  ],
  products: ['assets/icon.png', 'assets/notes.md', 'assets/logo.svg', 'assets/fake.png'],
  ...extra,
});

const overview = (tasks, extra = {}) => ({
  run: { runId: RUN, startedAt: '2026-12-25T10:00:00.000Z', finishedAt: '2026-12-25T11:00:00.000Z', tasks: Object.fromEntries(tasks.filter((t) => t.record).map((t) => [t.id, t.record])) },
  live: false,
  plan: { goal: 'Goal', tasks },
  counts: { done: tasks.length },
  ...extra,
});

const FILES = {
  'assets/icon.png': ['image/png', 'PNG'],
  'assets/fake.png': ['application/octet-stream', '<script>'],
  'assets/notes.md': ['text/plain', `# Notes\n\n${HOSTILE}`],
  'assets/logo.svg': ['application/octet-stream', '<svg/>'],
};

function open(view) {
  const asked = [];
  const listeners = new Set();
  const api = {
    asked,
    async file(path) {
      asked.push(path);
      const query = new URL(path, 'http://panel').searchParams;
      assert.ok(path.startsWith(`/api/runs/${RUN}/product?`));
      assert.equal(query.get('task'), 'T2');
      const [type, text] = FILES[query.get('path')];
      return { type, blob: new Blob([text]) };
    },
  };
  const store = {
    state: { loaded: true, overview: view, events: [], docs: [] },
    subscribe: (fn) => (listeners.add(fn), () => listeners.delete(fn)),
  };
  const page = runView.render({ api, store, navigate() {} });
  views.push(page);
  return { page, el: page.el, api, store, redraw: () => listeners.forEach((fn) => fn(store.state)) };
}

const select = (p, id) => p.el.querySelectorAll('button.task-id').find((b) => b.textContent === id).dispatch('click');
const side = (p) => p.el.querySelector('aside.run-side');
const headings = (p) => side(p).querySelectorAll('h3').map((n) => n.textContent);

test('the model tells a product from a build task', () => {
  const model = (task) => buildRunModel(overview([task]), [], []).tasks[0];
  const done = model(assetTask(doneRecord()));
  assert.equal(done.kind, 'asset');
  assert.equal(done.reviewed, LABEL);
  assert.deepEqual(done.criteria.map((c) => c.verdict), ['met', 'not met', 'cannot tell']);

  const planned = model(assetTask(null));
  assert.equal(planned.kind, 'asset');
  assert.equal(planned.reviewed, null);
  assert.deepEqual(planned.criteria.map((c) => [c.criterion, c.verdict]), [['is round', null], ['is blue', null], ['is sharp', null]]);

  // Blocked: its verdicts, and not called reviewed.
  const blocked = model(assetTask(doneRecord({ status: 'blocked', checked: undefined, products: undefined })));
  assert.equal(blocked.reviewed, null);
  assert.equal(blocked.criteria[1].verdict, 'not met');

  const build = model(buildTask);
  assert.deepEqual([build.kind, build.reviewed, build.criteria, build.products], [null, null, [], []]);
  // Rewritten by hand from a product into a build task: tested after all.
  const rewritten = model({ ...buildTask, record: { ...buildTask.record, kind: 'asset', criteria: doneRecord().criteria } });
  assert.deepEqual([rewritten.kind, rewritten.reviewed, rewritten.criteria], [null, null, []]);
});

test('a finished product is shown as reviewed, with its verdicts and files', async () => {
  const p = open(overview([buildTask, assetTask(doneRecord())]));
  const [codeRow, iconRow] = p.el.querySelectorAll('tbody tr');
  assert.ok(iconRow.textContent.includes(LABEL));
  assert.ok(iconRow.textContent.includes('asset'));
  assert.ok(!codeRow.textContent.includes(LABEL));
  assert.ok(p.el.querySelector('header').textContent.includes(`1 ${LABEL}`));

  await select(p, 'T2');
  await settle();
  assert.deepEqual(headings(p), ['Criteria', 'Products', 'Attempts']);
  assert.ok(side(p).querySelector('.reviewed-note').textContent === LABEL);
  assert.deepEqual(side(p).querySelectorAll('li.finding .badge').map((b) => b.textContent), ['Met', 'Not met', 'Cannot tell']);
  assert.ok(side(p).querySelectorAll('li.finding')[1].textContent.includes('it is red'));
  assert.equal(side(p).querySelector('ol.attempt-list').textContent.includes('review passed'), true);

  // Model text stays text: the only image is the product, named by its path.
  assert.ok(side(p).querySelectorAll('li.finding')[0].textContent.includes(HOSTILE));
  const images = p.el.querySelectorAll('img');
  assert.deepEqual(images.map((i) => i.getAttribute('alt')), ['assets/icon.png']);
  assert.equal(live.get(images[0].getAttribute('src')).type, 'image/png');

  const [icon, notes, logo, fake] = side(p).querySelectorAll('li.product');
  assert.ok(icon.textContent.includes('assets/icon.png'));
  assert.ok(fake.textContent.includes('does not hold the image'));

  // Text opens in place, once asked for.
  assert.equal(p.api.asked.length, 2);
  const details = notes.querySelector('details');
  details.open = true;
  await details.dispatch('toggle');
  assert.equal(notes.querySelector('.prose h2').textContent, 'Notes');
  assert.ok(notes.querySelector('.prose').textContent.includes(HOSTILE));

  // Anything else is saved, never opened, and never with a type that renders.
  await logo.querySelector('button').dispatch('click');
  const saved = StubElement.clicked.pop();
  assert.equal(saved.getAttribute('download'), 'logo.svg');
  assert.equal(live.get(saved.getAttribute('href')).type, 'application/octet-stream');
  p.page.destroy();
});

test('images are fetched once, and their blob URLs go when the view changes', async () => {
  live.clear();
  const p = open(overview([buildTask, assetTask(doneRecord({ products: ['assets/icon.png'] }))]));
  await select(p, 'T2');
  await settle();
  const image = p.el.querySelector('img');
  p.store.state = { ...p.store.state, overview: { ...p.store.state.overview, costUsd: 3 } };
  p.redraw();
  await settle();
  assert.equal(p.el.querySelector('img'), image, 'a redraw keeps the image');
  assert.equal(p.api.asked.length, 1);
  assert.equal(live.size, 1);

  await select(p, 'T1');
  assert.equal(live.size, 0, 'selecting another task revokes');
  assert.equal(p.el.querySelector('img'), null);

  await select(p, 'T2');
  await settle();
  assert.equal(live.size, 1);
  p.page.destroy();
  assert.equal(live.size, 0, 'leaving the view revokes');

  // Bytes that arrive after the view is gone make no URL.
  const late = open(overview([assetTask(doneRecord({ products: ['assets/icon.png'] }))]));
  void select(late, 'T2');
  late.page.destroy();
  await settle();
  assert.equal(late.api.asked.length, 1);
  assert.equal(live.size, 0);
});

test('a failed image says why and can be tried again', async () => {
  const p = open(overview([assetTask(doneRecord({ products: ['assets/icon.png'] }))]));
  const { file } = p.api;
  p.api.file = async () => {
    throw new Error('it is over the limit');
  };
  await select(p, 'T2');
  await settle();
  const item = side(p).querySelector('li.product');
  assert.ok(item.textContent.includes('it is over the limit'));
  p.api.file = file;
  await item.querySelector('button').dispatch('click');
  assert.ok(item.querySelector('img'));
  p.page.destroy();
});

test('a product not run yet shows its criteria; one without a commit only its paths', async () => {
  const planned = open(overview([assetTask(null)]));
  await select(planned, 'T2');
  assert.deepEqual(headings(planned), ['Criteria', 'Attempts']);
  assert.ok(side(planned).textContent.includes('Not judged yet'));
  assert.ok(!planned.el.textContent.includes(LABEL));
  planned.page.destroy();

  const bare = open(overview([assetTask(doneRecord({ commit: undefined }))]));
  await select(bare, 'T2');
  await settle();
  assert.equal(bare.api.asked.length, 0);
  assert.ok(side(bare).textContent.includes('assets/icon.png'));
  bare.page.destroy();
});

test('a build task has none of it', async () => {
  const p = open(overview([buildTask]));
  await select(p, 'T1');
  assert.deepEqual(headings(p), ['Acceptance', 'Attempts']);
  assert.ok(!p.el.textContent.includes('reviewed'));
  assert.ok(!side(p).textContent.includes('Kind'));
  assert.ok(side(p).querySelector('ol.attempt-list').textContent.includes('passed'));
  p.page.destroy();
});

test('History does not call a product tested either', async () => {
  const record = doneRecord();
  const detail = {
    runId: RUN, goal: 'Goal', files: [], state: overview([]).run,
    tasks: [buildTask.record, record].map((r) => ({ id: r.id, record: r, attempts: r.attempts.map((a) => ({ attempt: a.attempt, record: a, files: [] })) })),
  };
  const api = { get: async (path) => (path.startsWith('/api/journal') ? { events: [] } : detail) };
  const render = async (segments) => {
    const view = historyView.render({ api, store: { state: { overview: null } }, segments, navigate() {} });
    await settle();
    return view.el;
  };
  const rows = (await render([RUN])).querySelectorAll('tbody tr');
  assert.ok(!rows[0].textContent.includes(LABEL));
  assert.ok(rows[1].textContent.includes(LABEL));
  assert.ok(rows[1].textContent.includes('review passed'));
  assert.equal((await render([RUN, 'T2', '1'])).querySelector('header .badge').textContent, 'Review passed');
  assert.equal((await render([RUN, 'T1', '1'])).querySelector('header .badge').textContent, 'Passed');
});

test('api.get still answers and refuses as before', async () => {
  let unauthorized = 0;
  const api = createApi({ token: 'secret', header: 'x-kalfa-token', onUnauthorized: () => (unauthorized += 1) });
  let answer = new Response('{"a":1}');
  let sent;
  globalThis.fetch = async (_path, init) => ((sent = init), answer);
  assert.deepEqual(await api.get('/x'), { a: 1 });
  assert.equal(sent.headers['x-kalfa-token'], 'secret');
  answer = new Response('{"ok":true}');
  assert.deepEqual(await api.post('/x', { b: 2 }), { ok: true });
  assert.deepEqual([sent.method, sent.body, sent.headers['content-type']], ['POST', '{"b":2}', 'application/json']);
  answer = new Response('{"error":{"code":"not_found","message":"gone"}}', { status: 404 });
  await assert.rejects(api.get('/x'), { status: 404, code: 'not_found', message: 'gone' });
  answer = new Response('not json', { status: 500 });
  await assert.rejects(api.get('/x'), { status: 500, code: 'http_error', message: 'The panel answered 500.' });
  answer = new Response('{}', { status: 401 });
  await assert.rejects(api.get('/x'), { status: 401 });
  assert.equal(unauthorized, 1);
  globalThis.fetch = async () => {
    throw new Error('refused');
  };
  await assert.rejects(api.get('/x'), { status: 0, code: 'unreachable' });
});

test('api.file sends the token and turns a refusal into its message', async () => {
  let unauthorized = 0;
  const api = createApi({ token: 'secret', header: 'x-kalfa-token', onUnauthorized: () => (unauthorized += 1) });
  let answer = new Response('PNG', { headers: { 'content-type': 'Image/PNG; x=1' } });
  let sent;
  globalThis.fetch = async (_path, init) => ((sent = init), answer);
  const got = await api.file('/x');
  assert.equal(sent.headers['x-kalfa-token'], 'secret');
  assert.equal(got.type, 'image/png');
  assert.equal(await got.blob.text(), 'PNG');

  answer = new Response(JSON.stringify({ error: { code: 'product_too_large', message: 'too big' } }), { status: 413 });
  await assert.rejects(api.file('/x'), { status: 413, code: 'product_too_large', message: 'too big' });
  answer = new Response('{}', { status: 401 });
  await assert.rejects(api.file('/x'), { status: 401 });
  assert.equal(unauthorized, 1);
});
