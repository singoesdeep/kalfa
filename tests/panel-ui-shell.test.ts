import { afterAll, describe, expect, it, vi } from 'vitest';
import { installDom, StubElement } from './panel-dom-stub.js';

/**
 * The shell itself (finding 20261204-171053:P4:2): boot the real `main.js`
 * against a minimal DOM, a scripted `fetch` and a stand-in EventSource, and
 * watch the mounted run indicator through polls that succeed, fail, recover
 * and are finally refused with a 401.
 */

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Any = any;

const body = installDom();
const app = new StubElement('div');
app.setAttribute('id', 'app');
(document as unknown as Record<string, unknown>)['documentElement'] = new StubElement('html');
body.append(app);

const g = globalThis as Record<string, unknown>;
const media = () => ({ matches: true, addEventListener() {} });
g['window'] = {
  location: { search: '?token=t0k', pathname: '/', hash: '#/run' },
  history: { replaceState() {} },
  addEventListener() {},
  matchMedia: media,
};
const session = new Map<string, string>();
g['sessionStorage'] = { getItem: (k: string) => session.get(k) ?? null, setItem: (k: string, v: string) => session.set(k, v) };
g['EventSource'] = class {
  readyState = 1;
  constructor(readonly url: string) {}
  addEventListener() {}
  close() {
    this.readyState = 2;
  }
};

type OverviewAnswer = 'ok' | 'down' | 'refused';
let overviewAnswer: OverviewAnswer = 'ok';
const overviewCalls: OverviewAnswer[] = [];
const OVERVIEW = {
  run: { runId: 'R1', startedAt: '2026-12-01T12:00:00.000Z', tasks: {} },
  live: true,
  plan: { goal: 'G', tasks: [] },
  repo: { name: 'repo', branch: 'main' },
};
const json = (status: number, data: Any) => ({ status, ok: status >= 200 && status < 300, json: async () => data });
g['fetch'] = async (path: string) => {
  if (path === '/api/ping') return json(200, { ok: true });
  if (path === '/api/overview') {
    overviewCalls.push(overviewAnswer);
    if (overviewAnswer === 'down') throw new TypeError('Failed to fetch');
    if (overviewAnswer === 'refused') return json(401, { error: { code: 'unauthorized', message: 'stale token' } });
    return json(200, OVERVIEW);
  }
  if (path.startsWith('/api/journal')) return json(200, { events: [] });
  if (path === '/api/docs') return json(200, { docs: [] });
  return json(200, {});
};

vi.useFakeTimers({ now: new Date('2026-12-01T12:05:00.000Z') });
afterAll(() => vi.useRealTimers());

const indicator = (): StubElement => body.querySelector('a.run-indicator')!;
/** Run the next overview poll (polls are 3 s apart) and let its promises settle. */
const nextPoll = async (): Promise<void> => {
  await vi.advanceTimersByTimeAsync(3000);
};

describe('Shell run indicator (P4:2)', () => {
  it('goes stale on a failed poll, comes back live after a good one, and stays "Not connected" after a 401 whatever the timer does', async () => {
    await import('../internal/panelui/ui/js/main.js');
    await vi.advanceTimersByTimeAsync(0);

    // A good poll: live, with the elapsed time ticking.
    expect(overviewCalls).toEqual(['ok']);
    expect(indicator().dataset['state']).toBe('live');
    expect(indicator().querySelector('.run-indicator-time')).not.toBeNull();
    await vi.advanceTimersByTimeAsync(1000);
    expect(indicator().dataset['state']).toBe('live');

    // The server stops answering: the last overview is kept, but the run is not called live.
    overviewAnswer = 'down';
    await nextPoll();
    expect(overviewCalls.at(-1)).toBe('down');
    expect(indicator().dataset['state']).toBe('problem');
    expect(indicator().dataset['stale']).toBe('true');
    expect(indicator().textContent).not.toContain('Live');
    expect(indicator().querySelector('.run-indicator-time')).toBeNull();
    // The elapsed-time tick does not bring "Live" back from the stale overview.
    await vi.advanceTimersByTimeAsync(1500);
    expect(indicator().dataset['state']).toBe('problem');
    expect(indicator().textContent).not.toContain('Live');

    // It answers again: live again.
    overviewAnswer = 'ok';
    await nextPoll();
    expect(overviewCalls.at(-1)).toBe('ok');
    expect(indicator().dataset['state']).toBe('live');
    expect(indicator().dataset['stale']).toBeUndefined();

    // The token is refused: "Not connected", and neither the store nor the timer overwrite it.
    overviewAnswer = 'refused';
    await nextPoll();
    expect(overviewCalls.at(-1)).toBe('refused');
    expect(indicator().dataset['state']).toBe('problem');
    expect(indicator().textContent).toContain('Not connected');
    await vi.advanceTimersByTimeAsync(10_000);
    expect(indicator().dataset['state']).toBe('problem');
    expect(indicator().textContent).toContain('Not connected');
    expect(indicator().querySelector('.run-indicator-time')).toBeNull();
    // The shell stopped polling once refused.
    expect(overviewCalls.filter((a) => a === 'refused')).toHaveLength(1);
  });
});
