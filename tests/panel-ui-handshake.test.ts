import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join } from 'node:path';
import { createPanelServer, type PanelServer } from '../src/panel/server.js';
import { StubElement, installDom } from './panel-dom-stub.js';

/**
 * The token handshake in the shipped `js/main.js`, executed: the module runs
 * against a controlled `location` and `history`, and every `fetch` it makes
 * goes to a real panel server on 127.0.0.1. A module that never pings, sends
 * the wrong token, or leaves the token in the address bar fails here.
 */

const realFetch = globalThis.fetch;
const realSetTimeout = globalThis.setTimeout;
const realSetInterval = globalThis.setInterval;

let server: PanelServer;
let port: number;
let repo: string;
let timers: Array<ReturnType<typeof setTimeout>> = [];
let sent: Array<{ path: string; token: string | null }> = [];
let replaced: string[] = [];
let streams: StubEventSource[] = [];
let pending = 0;

class StubEventSource {
  closed = false;
  constructor(readonly url: string) {
    streams.push(this);
  }
  addEventListener(): void {}
  close(): void {
    this.closed = true;
  }
}

/** Install a browser at `href`: DOM stub, location, history, storage, and a fetch to the real server. */
function installBrowser(href: string): { body: StubElement; location: URL } {
  const body = installDom();
  const app = new StubElement('div');
  app.id = 'app';
  body.append(app);
  const g = globalThis as Record<string, unknown>;
  const doc = g['document'] as Record<string, unknown>;
  doc['documentElement'] = new StubElement('html');
  doc['title'] = '';

  const location = new URL(href);
  const store = new Map<string, string>();
  g['sessionStorage'] = {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => void store.set(k, String(v)),
  };
  g['EventSource'] = StubEventSource;
  g['window'] = {
    location,
    history: {
      replaceState: (_state: unknown, _title: string, url: string) => {
        replaced.push(url);
        const next = new URL(url, location.href);
        location.search = next.search;
        location.hash = next.hash;
        location.pathname = next.pathname;
      },
    },
    matchMedia: () => ({ matches: true, addEventListener: () => undefined }),
    addEventListener: () => undefined,
  };
  g['fetch'] = async (input: string, init?: RequestInit) => {
    const url = new URL(input, location.href);
    const headers = new Headers(init?.headers);
    sent.push({ path: `${url.pathname}${url.search}`, token: headers.get('x-kalfa-token') });
    pending += 1;
    try {
      const res = await realFetch(url, init);
      // The shell reads the body next; buffer it so the request is over when this settles.
      const body = await res.arrayBuffer();
      return new Response(body, { status: res.status, headers: res.headers });
    } finally {
      pending -= 1;
    }
  };
  // Track the shell's timers so the polls stop when the test ends.
  g['setTimeout'] = ((fn: () => void, ms?: number) => {
    const t = realSetTimeout(fn, ms);
    timers.push(t);
    return t;
  }) as typeof setTimeout;
  g['setInterval'] = ((fn: () => void, ms?: number) => {
    const t = realSetInterval(fn, ms);
    timers.push(t);
    return t;
  }) as typeof setInterval;
  return { body, location };
}

async function until(check: () => boolean, what: string): Promise<void> {
  const deadline = Date.now() + 5000;
  while (!check()) {
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`);
    await new Promise((r) => realSetTimeout(r, 10));
  }
}

beforeEach(async () => {
  repo = mkdtempSync(join(tmpdir(), 'kalfa-ui-handshake-'));
  execFileSync('git', ['init', '-q'], { cwd: repo, stdio: 'ignore' });
  server = createPanelServer({ cwd: repo, port: 0 });
  port = await server.listen();
  sent = [];
  replaced = [];
  streams = [];
  timers = [];
  pending = 0;
  vi.resetModules();
});

afterEach(async () => {
  // Let requests in flight settle first, so the store re-arms its poll on a tracked timer.
  await until(() => pending === 0, 'requests in flight');
  await new Promise((r) => realSetTimeout(r, 20));
  for (const t of timers) {
    clearTimeout(t);
    clearInterval(t);
  }
  const g = globalThis as Record<string, unknown>;
  g['fetch'] = realFetch;
  g['setTimeout'] = realSetTimeout;
  g['setInterval'] = realSetInterval;
  await server.close();
  rmSync(repo, { recursive: true, force: true });
});

describe('the UI token handshake, run in the shipped module', () => {
  it('strips the token from the address bar, pings with it, and shows the authenticated overview', async () => {
    const { body, location } = installBrowser(
      `http://127.0.0.1:${port}/?token=${encodeURIComponent(server.token)}&keep=1#/run`,
    );
    await import('../internal/panelui/ui/js/main.js');

    // The address bar loses the token, and only the token.
    expect(replaced).toEqual(['/?keep=1#/run']);
    expect(location.href).toBe(`http://127.0.0.1:${port}/?keep=1#/run`);
    expect(location.href).not.toContain(server.token);

    // The first request is the ping, carrying the launch token as a header.
    await until(() => sent.length > 0, 'the ping');
    expect(sent[0]).toEqual({ path: '/api/ping', token: server.token });

    // The real server accepted it, so the shell went on to the overview and drew the repository it names.
    await until(() => body.textContent.includes(basename(repo)), 'the overview to reach the UI');
    expect(sent.some((r) => r.path === '/api/overview')).toBe(true);
    for (const r of sent) expect(r.token).toBe(server.token);
    expect(body.textContent).not.toContain('Not connected');
    expect(body.querySelector('a.run-indicator')?.dataset['state']).toBe('none');
  });

  it('sends exactly the token it was given: a stale one is refused and the UI says so', async () => {
    const { body, location } = installBrowser(`http://127.0.0.1:${port}/?token=stale-token#/run`);
    await import('../internal/panelui/ui/js/main.js');

    expect(location.search).toBe('');
    await until(() => body.textContent.includes('Not connected'), 'the unauthorized state');
    expect(sent).toEqual([{ path: '/api/ping', token: 'stale-token' }]);
    expect(body.textContent).toContain('This page’s token is stale');
    expect(body.textContent).not.toContain(basename(repo));
  });
});
