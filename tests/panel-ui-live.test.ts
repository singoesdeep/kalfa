import { afterEach, describe, expect, it, vi } from 'vitest';
import { installDom, StubNode, type StubElement } from './panel-dom-stub.js';

/**
 * The live parts of the panel UI (findings 20261204-171053:P4:1–P4:7, P5:1):
 * the shell's store, the run indicator, and the Run and Commands views,
 * rendered for real against a minimal DOM and a scripted API.
 */

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;

const body = installDom();

const { createStore } = await import('../internal/panelui/ui/js/store.js');
const { createIndicator } = await import('../internal/panelui/ui/js/indicator.js');
const runView = await import('../internal/panelui/ui/js/views/run.js');
const commandsView = await import('../internal/panelui/ui/js/views/commands.js');
const documentsView = await import('../internal/panelui/ui/js/views/documents.js');

const tick = async (n = 5): Promise<void> => {
  for (let i = 0; i < n; i += 1) await new Promise((r) => setTimeout(r, 0));
};

function deferred<T>(): { promise: Promise<T>; resolve: (v: T) => void } {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => (resolve = r));
  return { promise, resolve };
}

interface FakeSource {
  path: string;
  handlers: Record<string, (data: Any) => void>;
  closed: boolean;
  readyState: number;
  close(): void;
}

/** An API whose GETs a test answers per path, and whose streams it drives by hand. */
function scriptedApi(answer: (path: string) => Any) {
  const gets: string[] = [];
  const streams: FakeSource[] = [];
  return {
    gets,
    streams,
    async get(path: string) {
      gets.push(path);
      return answer(path);
    },
    post: async () => {
      throw new Error('not posting here');
    },
    stream(path: string, handlers: Record<string, (data: Any) => void>) {
      const s: FakeSource = {
        path,
        handlers,
        closed: false,
        readyState: 1,
        close() {
          this.closed = true;
          this.readyState = 2;
        },
      };
      streams.push(s);
      return s;
    },
  };
}

const ev = (seq: number, runId: string, description: string, extra: Any = {}) => ({
  seq,
  description,
  event: { at: '2026-12-01T12:00:00.000Z', runId, type: 'note', ...extra },
});

const runOverview = (runId: string, extra: Any = {}) => ({
  run: { runId, startedAt: '2026-12-01T12:00:00.000Z', tasks: {} },
  live: true,
  plan: { goal: `Goal ${runId}`, tasks: [] },
  ...extra,
});

const feedTexts = (el: StubElement): string[] => el.querySelectorAll('ol.feed li.feed-line .feed-text').map((li) => li.textContent);

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()!();
  vi.useRealTimers();
  body.textContent = '';
});

describe('Run view live feed (P4:1)', () => {
  it('keeps the live feed isolated and recovers when the current run directory returns', async () => {
    let directoryExists = false;
    let currentJournalRun = 'A';
    const api = scriptedApi((path) => {
      if (path === '/api/overview') return runOverview('A');
      if (path === '/api/docs') return { docs: [] };
      if (path.startsWith('/api/journal?')) {
        const query = new URLSearchParams(path.split('?')[1]);
        const asked = query.get('runId');
        if (asked && !directoryExists) throw Object.assign(new Error('No such run'), { status: 404 });
        const runId = asked ?? currentJournalRun;
        const events = directoryExists || runId !== 'A'
          ? [ev(5, runId, runId === 'A' ? 'missed during disconnect' : 'other run catch-up')]
          : [ev(1, 'A', 'before stream')];
        return {
          runId,
          events: events.filter((event) => event.seq > Number(query.get('after'))),
          problem: runId === 'B' ? 'Other run warning' : null,
        };
      }
      throw new Error(path);
    });
    const store = createStore(api);
    cleanups.push(() => store.stop());
    const view = runView.render({ api, store, navigate: () => {} });
    cleanups.push(() => view.destroy());
    store.start();
    await tick();
    expect(feedTexts(view.el)).toEqual(['before stream']);
    const fallback = api.streams[0]!;
    expect(fallback.path).toBe('/api/journal/stream');

    currentJournalRun = 'B';
    fallback.handlers['open']!(null);
    fallback.handlers['journal']!(ev(3, 'B', 'other run stream'));
    fallback.handlers['journal']!(ev(4, 'A', 'from fallback stream'));
    await tick();
    expect(feedTexts(view.el)).toEqual(['before stream', 'from fallback stream']);
    expect(store.state.journalProblem).toBeNull();

    fallback.close();
    store.refresh();
    await tick();
    const reopened = api.streams.at(-1)!;
    expect(reopened).not.toBe(fallback);
    expect(reopened.path).toBe('/api/journal/stream');

    directoryExists = true;
    store.refresh();
    await tick();
    expect(reopened.closed).toBe(true);
    const scoped = api.streams.at(-1)!;
    expect(scoped.path).toBe('/api/journal/stream?runId=A');
    scoped.handlers['journal']!(ev(6, 'A', 'from restored scoped stream'));
    await tick();
    expect(feedTexts(view.el)).toEqual(['before stream', 'from fallback stream', 'missed during disconnect', 'from restored scoped stream']);
  });

  it('scopes the stream and catch-up to the run, and shows events a late catch-up recovers in order', async () => {
    let overview: Any = runOverview('A');
    const journal: Array<{ after: string; d: ReturnType<typeof deferred<Any>> }> = [];
    const api = scriptedApi((path) => {
      if (path === '/api/overview') return overview;
      if (path === '/api/docs') return { docs: [] };
      if (path.startsWith('/api/journal?')) {
        const d = deferred<Any>();
        journal.push({ after: new URLSearchParams(path.split('?')[1]).get('after')!, d });
        return d.promise;
      }
      throw new Error(path);
    });
    const store = createStore(api);
    cleanups.push(() => store.stop());
    const view = runView.render({ api, store, navigate: () => {} });
    cleanups.push(() => view.destroy());
    store.start();
    await tick();
    // First catch-up for run A.
    expect(api.gets.filter((p) => p.startsWith('/api/journal?'))[0]).toContain('runId=A');
    journal[0]!.d.resolve({ events: [ev(1, 'A', 'one'), ev(2, 'A', 'two')] });
    await tick();
    expect(api.streams).toHaveLength(1);
    expect(api.streams[0]!.path).toBe('/api/journal/stream?runId=A');
    expect(feedTexts(view.el)).toEqual(['one', 'two']);

    // A reconnect: its catch-up is pending when a newer event arrives on the stream.
    api.streams[0]!.handlers['open']!(null);
    await tick();
    const reconnect = journal[journal.length - 1]!;
    expect(reconnect.after).toBe('2');
    api.streams[0]!.handlers['journal']!(ev(6, 'A', 'six'));
    await tick();
    expect(feedTexts(view.el)).toEqual(['one', 'two', 'six']);
    reconnect.d.resolve({ events: [ev(3, 'A', 'three'), ev(4, 'A', 'four'), ev(5, 'A', 'five'), ev(6, 'A', 'six')] });
    await tick();
    expect(feedTexts(view.el)).toEqual(['one', 'two', 'three', 'four', 'five', 'six']);

    // This time, a stream event beyond a gap is already rendered when the reconnect starts.
    api.streams[0]!.handlers['journal']!(ev(9, 'A', 'a-nine'));
    await tick();
    expect(feedTexts(view.el)).toEqual(['one', 'two', 'three', 'four', 'five', 'six', 'a-nine']);
    const requestCount = journal.length;
    api.streams[0]!.handlers['open']!(null);
    await tick();
    expect(journal).toHaveLength(requestCount + 1);
    const afterStreamGap = journal[requestCount]!;
    expect(afterStreamGap.after).toBe('6');
    afterStreamGap.d.resolve({ events: [ev(7, 'A', 'a-seven'), ev(8, 'A', 'a-eight'), ev(9, 'A', 'a-nine')] });
    await tick();
    expect(feedTexts(view.el)).toEqual(['one', 'two', 'three', 'four', 'five', 'six', 'a-seven', 'a-eight', 'a-nine']);

    // A run switch: the stream is reopened for the new run, and the old run's events stay out.
    overview = runOverview('B');
    store.refresh();
    await tick();
    const switchCatchUp = journal[journal.length - 1]!;
    expect(api.gets.filter((p) => p.startsWith('/api/journal?')).at(-1)).toContain('runId=B');
    switchCatchUp.d.resolve({ events: [ev(7, 'B', 'b-seven')] });
    await tick();
    expect(api.streams[0]!.closed).toBe(true);
    expect(api.streams[api.streams.length - 1]!.path).toBe('/api/journal/stream?runId=B');
    api.streams[0]!.handlers['journal']!(ev(8, 'A', 'stale-a'));
    api.streams[api.streams.length - 1]!.handlers['journal']!(ev(9, 'B', 'b-nine'));
    await tick();
    expect(feedTexts(view.el)).toEqual(['b-seven', 'b-nine']);
  });
});

describe('Run indicator (P4:2)', () => {
  const live = { overview: runOverview('A'), overviewError: null };

  it('stops calling a run live once a poll fails, and comes back after a successful one', () => {
    const el = document.createElement('a') as unknown as StubElement;
    const ind = createIndicator(el);
    ind.draw(live);
    expect(el.dataset['state']).toBe('live');
    ind.draw({ ...live, overviewError: new Error('down') });
    expect(el.dataset['state']).toBe('problem');
    expect(el.dataset['stale']).toBe('true');
    expect(el.textContent).not.toContain('Live');
    expect(el.querySelector('.run-indicator-time')).toBeNull();
    ind.draw(live);
    expect(el.dataset['state']).toBe('live');
    expect(el.dataset['stale']).toBeUndefined();
  });

  it('keeps showing "Not connected" after a refused token, whatever the timer and the store do', () => {
    vi.useFakeTimers();
    const el = document.createElement('a') as unknown as StubElement;
    const listeners = new Set<(s: Any) => void>();
    const store = { state: live, subscribe: (fn: (s: Any) => void) => (listeners.add(fn), () => listeners.delete(fn)) };
    const ind = createIndicator(el);
    ind.start(store);
    vi.advanceTimersByTime(1100);
    expect(el.dataset['state']).toBe('live');
    ind.disconnect();
    vi.advanceTimersByTime(5000);
    for (const fn of listeners) fn(live);
    expect(el.dataset['state']).toBe('problem');
    expect(el.textContent).toContain('Not connected');
  });
});

/** A store stand-in the Run view draws from; `set` changes its state and tells the view. */
function fakeStore(state: Any) {
  const listeners = new Set<(s: Any) => void>();
  return {
    state,
    subscribe: (fn: (s: Any) => void) => (listeners.add(fn), () => listeners.delete(fn)),
    refresh() {},
    set(next: Any) {
      Object.assign(this.state, next);
      for (const fn of listeners) fn(this.state);
    },
  };
}

const RUN = 'R-1';
function taskOverview(record: Any, task: Any = {}) {
  return {
    run: { runId: RUN, startedAt: '2026-12-01T12:00:00.000Z', finishedAt: '2026-12-01T13:00:00.000Z', tasks: { T1: record } },
    live: false,
    plan: { goal: 'G', tasks: [{ id: 'T1', title: 'The task', acceptance: ['first'], deps: [], files: [], ...task, record }] },
    counts: { blocked: record.status === 'blocked' ? 1 : 0 },
  };
}
const attempt = (n: number) => ({ attempt: n, agentCostUsd: 0, reviewCostUsd: 0, durationMs: 1, gates: [], reviewFindings: 0, blockingFindings: 0, outcome: 'gate_failed' });

function renderRun(state: Any, api: Any = scriptedApi(() => ({}))) {
  const store = fakeStore({ loaded: true, overviewError: null, events: [], docs: [], journalProblem: null, ...state });
  const view = runView.render({ api, store, navigate: () => {} });
  cleanups.push(() => view.destroy());
  return { store, el: view.el as StubElement };
}

describe('Run view journal rendering', () => {
  it('renders a sorted journal and merges interleaved backfill with linear row traversal', () => {
    const count = 128;
    const events = Array.from({ length: 2 * count + 1 }, (_, i) => ev(i + 1, RUN, String(i + 1)));
    const initial = events.filter((e) => e.seq % 2 === 1 && e.seq < 2 * count);
    // Count row visits through the sequence index or the DOM, independent of host speed.
    let indexedVisits = 0;
    const entries = Map.prototype[Symbol.iterator];
    const index = vi.spyOn(Map.prototype, Symbol.iterator).mockImplementation(function* (this: Map<unknown, unknown>) {
      for (const entry of entries.call(this)) {
        const node = entry[1] as StubElement | undefined;
        if (node?.classList?.contains('feed-line')) indexedVisits += 1;
        yield entry;
      }
    } as typeof entries);
    const siblings = vi.spyOn(StubNode.prototype, 'nextSibling', 'get');
    try {
      const { store, el } = renderRun({ overview: runOverview(RUN), events: initial });
      expect(feedTexts(el)).toEqual(initial.map((e) => e.description));
      expect(indexedVisits + siblings.mock.calls.length).toBeLessThanOrEqual(count);

      const priorRows = el.querySelectorAll('ol.feed li.feed-line');
      indexedVisits = 0;
      siblings.mockClear();
      store.set({ events });
      expect(feedTexts(el)).toEqual(events.map((e) => e.description));
      const mergedRows = el.querySelectorAll('ol.feed li.feed-line');
      expect(priorRows.every((row, i) => row === mergedRows[2 * i])).toBe(true);
      expect(indexedVisits + siblings.mock.calls.length).toBeLessThanOrEqual(events.length);

      indexedVisits = 0;
      siblings.mockClear();
      const tail = ev(events.length + 1, RUN, 'latest');
      store.set({ events: [...events, tail] });
      expect(feedTexts(el).at(-1)).toBe('latest');
      expect(indexedVisits + siblings.mock.calls.length).toBe(0);
    } finally {
      siblings.mockRestore();
      index.mockRestore();
    }
  });
});

const needsHrefs = (el: StubElement): string[] => el.querySelectorAll('ul.needs a').map((a) => a.getAttribute('href')!);

describe('Run view autopilot', () => {
  it('renders the chain and follows the report link through the Documents viewer', async () => {
    const chainId = '20261201-120000';
    const autopilot = {
      chainId, round: 0, hasReport: false,
      latestEvent: ev(4, RUN, 'Autopilot started', { type: 'auto_start', chainId }),
    };
    const { el, store } = renderRun({ overview: runOverview(RUN, { autopilot }) });
    const header = () => el.querySelector('header')!;
    expect(header().textContent).toContain(`Autopilot ${chainId} · round 0 · Autopilot started`);
    expect(header().querySelector('a')).toBeNull();

    store.set({ overview: runOverview(RUN, { autopilot: {
      ...autopilot, hasReport: true,
      latestEvent: ev(5, RUN, 'Autopilot ended · converged', { type: 'auto_end', chainId }),
    } }) });
    expect(header().textContent).toContain('Autopilot ended · converged');
    const href = header().querySelector('a')?.getAttribute('href');
    expect(href).toBe(`#/documents/auto/${chainId}`);
    const api = scriptedApi((path) => {
      expect(path).toBe(`/api/auto/${chainId}/report`);
      return { text: '# Converged\n', size: 12, truncated: false };
    });
    const report = documentsView.render({ api, segments: href!.split('/').slice(2) });
    cleanups.push(() => report.destroy());
    await tick();
    expect(api.gets).toEqual([`/api/auto/${chainId}/report`]);
    expect(report.el.querySelector('h2')?.textContent).toBe('Converged');

    store.set({ overview: runOverview('ordinary', { autopilot: null }) });
    expect(header().textContent).not.toContain('Autopilot');
  });
});

describe('Run view details (P4:4)', () => {
  it('redraws a changed reason, acceptance criterion, protected path and journal warning with status and counts unchanged', () => {
    const { store, el } = renderRun({ overview: taskOverview({ id: 'T1', status: 'blocked', attempts: [attempt(1)], reason: 'old reason', protectedPaths: ['tests/a.test.ts'] }) });
    expect(el.textContent).toContain('old reason');
    store.set({
      overview: taskOverview({ id: 'T1', status: 'blocked', attempts: [attempt(1)], reason: 'new reason', protectedPaths: ['tests/b.test.ts'] }, { acceptance: ['edited'] }),
      journalProblem: '2 journal lines could not be read',
    });
    expect(el.textContent).toContain('new reason');
    expect(el.textContent).not.toContain('old reason');
    expect(el.textContent).toContain('tests/b.test.ts');
    expect(el.textContent).toContain('edited');
    expect(el.textContent).toContain('2 journal lines could not be read');
  });
});

describe('Run view evidence links (P4:5, P5:1)', () => {
  it('links a blocked task to the attempt the runner recorded, not the attempt count', () => {
    // A resume restarts numbering: two records both numbered 1.
    const { el } = renderRun({ overview: taskOverview({ id: 'T1', status: 'blocked', attempts: [attempt(1), attempt(1)], reason: 'r' }) });
    expect(needsHrefs(el)).toEqual([`#/history/${RUN}/T1/1/decision.json`]);
  });

  it('links a task blocked before any attempt to its block report', () => {
    const { el } = renderRun({
      overview: taskOverview({ id: 'T1', status: 'blocked', attempts: [], reason: 'r' }),
      docs: [{ kind: 'blocked', root: 'worktree', path: 'BLOCKED.md' }],
    });
    expect(needsHrefs(el)).toContain('#/documents/worktree/BLOCKED.md');
    expect(el.querySelectorAll('ul.needs li')[0]!.querySelector('a')).not.toBeNull();
  });

  it('links changed tests to the attempt whose protected_paths_touched event flagged them', () => {
    const flagged = (n: number) => ({ seq: n, description: 'tests changed', event: { at: 'x', runId: RUN, type: 'protected_paths_touched', taskId: 'T1', attempt: n, files: ['tests/a.test.ts'] } });
    // The first attempt flagged the change before it was recorded.
    const first = renderRun({ overview: taskOverview({ id: 'T1', status: 'running', attempts: [], protectedPaths: ['tests/a.test.ts'] }), events: [flagged(1)] });
    expect(needsHrefs(first.el)).toEqual([`#/history/${RUN}/T1/1/diff.patch`]);
    // A later attempt flagged it: one completed attempt is recorded, the link names attempt 2.
    const later = renderRun({ overview: taskOverview({ id: 'T1', status: 'done', attempts: [attempt(1)], protectedPaths: ['tests/a.test.ts'] }), events: [flagged(2)] });
    expect(needsHrefs(later.el)).toEqual([`#/history/${RUN}/T1/2/diff.patch`]);
  });
});

describe('Run view Start confirmation (P4:3)', () => {
  async function startLines(config: Any): Promise<string[]> {
    const api = scriptedApi((path) => {
      if (path === '/api/config') return { config };
      throw new Error(path);
    });
    const { el } = renderRun({ overview: { run: null } }, api);
    const start = el.querySelectorAll('button').find((b) => b.textContent.includes('Start run'))!;
    void start.dispatch('click');
    await tick();
    const dialog = body.querySelector('dialog')!;
    const lines = dialog.querySelectorAll('ul.dialog-list li').map((li) => li.textContent);
    await dialog.dispatch('close');
    return lines;
  }

  it('describes the task ceiling as cumulative per task, apart from the run and chain ceilings', async () => {
    const text = (await startLines({ policy: { max_run_cost_usd: 10, max_task_cost_usd: 2, max_chain_cost_usd: 30 } })).join('\n');
    expect(text).not.toContain('each invocation');
    expect(text).toMatch(/per task, counting everything spent on that task across all its attempts/);
    expect(text).toMatch(/stops that task, not the run/);
    expect(text).toMatch(/The whole run stops when one is reached/);
  });

  it('says Start needs a valid config file when kalfa.yaml is missing or broken', async () => {
    const missing = (await startLines(null)).join('\n');
    expect(missing).toMatch(/refuse to start/);
    expect(missing).not.toMatch(/spends until it finishes/);
    expect((await startLines({ problem: 'bad yaml' })).join('\n')).toMatch(/refuse to start/);
  });
});

const CATALOG = { commands: [{ id: 'alpha', description: 'A', options: [] }, { id: 'beta', description: 'B', options: [] }] };

describe('Commands view (P4:6, P4:7)', () => {
  it('applies a route that changed while the catalog was loading', async () => {
    const catalog = deferred<Any>();
    const api = scriptedApi((path) => {
      if (path === '/api/commands') return catalog.promise;
      if (path === '/api/jobs') return { jobs: [] };
      throw new Error(path);
    });
    const v = commandsView.render({ api, store: { refresh() {} }, segments: ['alpha'], navigate: () => {} });
    cleanups.push(() => v.destroy());
    v.update(['beta']);
    catalog.resolve(CATALOG);
    await tick();
    expect(v.el.querySelector('h2.mono')!.textContent).toBe('kalfa beta');
  });

  it('keeps the job links and a partly typed answer mounted across job polls', async () => {
    vi.useFakeTimers();
    const job = { id: '2', argv: ['spec'], status: 'running', acceptsInput: true, detached: false, startedAt: new Date().toISOString(), endedAt: null, exitCode: null, signal: null };
    const oldest = { ...job, id: '1', argv: ['doctor'], acceptsInput: false, status: 'exited', exitCode: 0, endedAt: job.startedAt };
    let jobs: Any[] = [oldest, job, { ...job, id: '3', argv: ['doctor'], acceptsInput: false }];
    const api = scriptedApi((path) => {
      if (path === '/api/commands') return CATALOG;
      if (path === '/api/jobs') return { jobs };
      throw new Error(path);
    });
    const v = commandsView.render({ api, store: { refresh() {} }, segments: ['job', '2'], navigate: () => {} });
    cleanups.push(() => v.destroy());
    await vi.advanceTimersByTimeAsync(0);
    const el = v.el as StubElement;
    body.append(el);
    const jobLink = (root: StubElement) => root.querySelectorAll('a').find((a) => a.getAttribute('href') === '#/commands/job/3') ?? null;
    const link = jobLink(el)!;
    const field = el.querySelector('form.console-input input')!;
    expect(link).not.toBeNull();
    expect(field).not.toBeNull();
    field.value = 'half an ans';
    // The selected job's metadata changes; the other job finishes.
    jobs = [oldest, { ...job, pid: 42 }, { ...jobs[2], status: 'exited', exitCode: 0, endedAt: new Date().toISOString() }];
    await vi.advanceTimersByTimeAsync(2000);
    const isAttached = (n: StubElement): boolean => {
      let at: Any = n;
      while (at && at !== el) at = at.parentNode;
      return at === el;
    };
    expect(isAttached(link)).toBe(true);
    expect(jobLink(el)).toBe(link);
    expect(isAttached(field)).toBe(true);
    expect(el.querySelector('form.console-input input')).toBe(field);
    expect(field.value).toBe('half an ans');
    expect(api.gets.filter((p) => p === '/api/jobs').length).toBeGreaterThanOrEqual(2);

    link.focus();
    expect(document.activeElement === (link as unknown as Element)).toBe(true);
    const newest = { ...job, id: '4', argv: ['validate'], acceptsInput: false };
    const showJobLinks = () => el.querySelectorAll('.job-list tbody a').map((a) => a.textContent);
    jobs = [...jobs, newest];
    await vi.advanceTimersByTimeAsync(2000);
    expect(showJobLinks()).toEqual(['#4', '#3', '#2', '#1']);
    expect(document.activeElement === (link as unknown as Element)).toBe(true);
    expect(jobLink(el)).toBe(link);

    jobs = jobs.slice(1);
    await vi.advanceTimersByTimeAsync(2000);
    expect(showJobLinks()).toEqual(['#4', '#3', '#2']);
    expect(document.activeElement === (link as unknown as Element)).toBe(true);
    expect(jobLink(el)).toBe(link);
  }, 10_000);

  it('keeps focus on a surviving job link when a poll saw the started job before its POST answered (20261206-001551:P1.7:1)', async () => {
    vi.useFakeTimers();
    const startedAt = new Date().toISOString();
    const job = (id: string, argv: string[]) => ({ id, argv, status: 'running', acceptsInput: false, detached: false, startedAt, endedAt: null, exitCode: null, signal: null });
    const first = job('1', ['alpha']);
    const second = job('2', ['beta']);
    let jobs: Any[] = [];
    const posted = deferred<Any>();
    const api = {
      ...scriptedApi((path) => {
        if (path === '/api/commands') return CATALOG;
        if (path === '/api/jobs') return { jobs };
        throw new Error(path);
      }),
      post: async () => posted.promise,
    };
    let v: Any;
    const navigate = (hash: string) => v.update(hash.replace(/^#\/commands\/?/, '').split('/').filter(Boolean));
    v = commandsView.render({ api, store: { refresh() {} }, segments: ['alpha'], navigate });
    cleanups.push(() => v.destroy());
    await vi.advanceTimersByTimeAsync(0);
    const el = v.el as StubElement;
    body.append(el);
    const showJobLinks = () => el.querySelectorAll('.job-list tbody a').map((a) => a.textContent);

    // Run alpha; its POST has not answered when the next poll already lists it, and a job started elsewhere.
    const submitted = el.querySelector('form.command-fields')!.dispatch('submit');
    jobs = [first, second];
    await vi.advanceTimersByTimeAsync(2000);
    expect(showJobLinks()).toEqual(['#2', '#1']);

    posted.resolve({ job: first });
    await submitted;
    await vi.advanceTimersByTimeAsync(0);
    expect(el.querySelector('h2.console-title')!.textContent).toBe('kalfa alpha');

    const link = el.querySelectorAll('.job-list tbody a').find((a) => a.textContent === '#2')!;
    link.focus();
    expect(document.activeElement === (link as unknown as Element)).toBe(true);
    jobs = [first, second, job('3', ['doctor'])];
    await vi.advanceTimersByTimeAsync(2000);
    expect(showJobLinks()).toEqual(['#3', '#2', '#1']);
    expect(document.activeElement === (link as unknown as Element)).toBe(true);
  }, 10_000);
});

describe('Commands view number fields', () => {
  it('refuses a Max Cost the browser could not parse instead of running without it', async () => {
    const catalog = {
      commands: [{
        id: 'auto', description: 'Autopilot', dangerous: true,
        options: [{ id: 'maxCost', flag: '--max-cost', kind: 'number', min: 0, fractional: true, help: 'ceiling' }],
      }],
    };
    const posts: Any[] = [];
    const api = {
      ...scriptedApi((path) => {
        if (path === '/api/commands') return catalog;
        if (path === '/api/jobs') return { jobs: [] };
        throw new Error(path);
      }),
      post: async (path: string, payload: Any) => {
        posts.push({ path, payload });
        return { job: { id: '9', argv: ['auto'], status: 'running', startedAt: new Date().toISOString() } };
      },
    };
    const v = commandsView.render({ api, store: { refresh() {} }, segments: ['auto'], navigate: () => {} });
    cleanups.push(() => v.destroy());
    const el = v.el as StubElement;
    body.append(el);
    await tick();

    const submitAndConfirm = async () => {
      // Not awaited: a dangerous submit waits for the dialog closed below.
      const submitted = el.querySelector('form.command-fields')!.dispatch('submit');
      await tick();
      // Confirm any dialog the submit opened, as an operator would.
      for (const dialog of body.querySelectorAll('dialog')) {
        dialog.returnValue = 'confirm';
        await dialog.dispatch('close');
      }
      await submitted;
      await tick();
    };

    // What a browser exposes for `1e` typed into <input type="number">.
    const input = el.querySelector('[name="maxCost"]')! as StubElement & { validity: Any };
    input.value = '';
    input.validity = { badInput: true };
    await input.dispatch('input');
    await submitAndConfirm();

    expect(posts).toEqual([]);
    expect(input.getAttribute('aria-invalid')).toBe('true');

    // The same field, completed, runs with the amount.
    input.value = '1.5';
    input.validity = { badInput: false };
    await input.dispatch('input');
    await submitAndConfirm();
    expect(posts).toHaveLength(1);
    expect(posts[0].payload).toMatchObject({ command: 'auto', values: { maxCost: 1.5 }, confirm: true });
  });
});
