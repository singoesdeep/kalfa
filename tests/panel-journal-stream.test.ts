import { afterEach, describe, expect, it } from 'vitest';
import { appendFileSync } from 'node:fs';
import { request, type ClientRequest, type IncomingMessage } from 'node:http';
import { cleanup, fabricate, gitRepo, panel, RUN_ID } from './panel-repo.js';

afterEach(cleanup);

interface Client {
  res: IncomingMessage;
  req: ClientRequest;
  /** Resolves with everything received once `pattern` has appeared. */
  waitFor(pattern: RegExp, ms?: number): Promise<string>;
  closed: Promise<void>;
}

function connect(port: number, path: string): Promise<Client> {
  return new Promise((resolve, reject) => {
    const req = request({ host: '127.0.0.1', port, path, headers: { host: `127.0.0.1:${port}` }, agent: false }, (res) => {
      let received = '';
      const waiters: Array<() => void> = [];
      res.setEncoding('utf8');
      res.on('data', (chunk: string) => {
        received += chunk;
        for (const w of waiters.splice(0)) w();
      });
      const closed = new Promise<void>((r) => {
        res.on('close', () => r());
        res.on('error', () => r());
      });
      resolve({
        res,
        req,
        closed,
        waitFor(pattern, ms = 5000) {
          return new Promise((ok, fail) => {
            const timer = setTimeout(() => fail(new Error(`timed out waiting for ${pattern}; got:\n${received}`)), ms);
            const check = (): void => {
              if (pattern.test(received)) {
                clearTimeout(timer);
                ok(received);
              } else waiters.push(check);
            };
            check();
          });
        },
      });
    });
    req.on('error', reject);
    req.end();
  });
}

const line = (event: Record<string, unknown>): string => `${JSON.stringify(event)}\n`;

describe('GET /api/journal/stream', () => {
  it('delivers an event appended after the client connected, with its description, and only that', async () => {
    const { cwd, journal } = fabricate();
    const p = await panel(cwd, { pollMs: 20 });
    const client = await connect(p.port, `/api/journal/stream?token=${encodeURIComponent(p.server.token)}`);
    expect(client.res.statusCode).toBe(200);
    expect(client.res.headers['content-type']).toBe('text/event-stream; charset=utf-8');
    await client.waitFor(/: open/);

    appendFileSync(
      journal,
      line({ at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, type: 'task_blocked', taskId: 'R1', attempt: 2, reason: 'gates kept failing' }),
    );
    const got = await client.waitFor(/event: journal/);
    const frame = got.slice(got.indexOf('id: '));
    expect(frame).toMatch(/^id: 5\nevent: journal\ndata: /);
    const data = JSON.parse(/data: (.*)\n/.exec(frame)![1]!);
    expect(data.seq).toBe(5);
    expect(data.event.type).toBe('task_blocked');
    expect(data.description).toBe('R1/2 BLOCKED — gates kept failing');
    // The backlog is not replayed on the stream.
    expect(got).not.toContain('run_start');

    client.req.destroy();
    await client.closed;
  });

  it('keeps streaming past entries that are not events, reports them, and the server stays up', async () => {
    const { cwd, journal } = fabricate();
    const p = await panel(cwd, { pollMs: 20 });
    const client = await connect(p.port, `/api/journal/stream?token=${encodeURIComponent(p.server.token)}`);
    await client.waitFor(/: open/);

    appendFileSync(journal, ['[1]', '42', JSON.stringify({ type: 'run_end', runId: null, at: 'x' })].join('\n') + '\n');
    appendFileSync(journal, line({ at: 'x', runId: RUN_ID, type: 'gates_done', taskId: 'R1', results: 'oops' }));
    appendFileSync(journal, line({ at: 'y', runId: RUN_ID, type: 'task_blocked', taskId: 'R1', reason: 'still here' }));
    await client.waitFor(/BLOCKED — still here/);
    // The problem frame is written after the poll's events and can arrive in
    // a later chunk than the last of them.
    const got = await client.waitFor(/event: problem\ndata: .*not a valid event/);
    expect(got).toContain('id: 5\n');
    expect(got).toContain('id: 6\n');

    // The process did not die and the server still answers.
    expect((await p.get('/api/journal')).status).toBe(200);
    client.req.destroy();
    await client.closed;
  });

  it('filters by runId, and refuses a runId that is not a run', async () => {
    const { cwd, journal } = fabricate();
    const p = await panel(cwd, { pollMs: 20 });
    const token = encodeURIComponent(p.server.token);
    const client = await connect(p.port, `/api/journal/stream?token=${token}&runId=${RUN_ID}`);
    await client.waitFor(/: open/);
    appendFileSync(journal, line({ at: 'x', runId: 'someone-else', type: 'run_end' }));
    appendFileSync(journal, line({ at: 'y', runId: RUN_ID, type: 'run_end' }));
    const got = await client.waitFor(/run finished/);
    expect(got).not.toContain('someone-else');
    expect(got).toContain('id: 6\n');
    client.req.destroy();
    await client.closed;

    const bad = await p.get(`/api/journal/stream?token=${token}&runId=..`);
    expect(bad.status).toBe(404);
  });

  it('needs the token', async () => {
    const p = await panel(gitRepo());
    const client = await connect(p.port, '/api/journal/stream');
    expect(client.res.statusCode).toBe(401);
    client.req.destroy();
  });

  it('sends keep-alive comments, and works before the journal exists', async () => {
    const cwd = gitRepo();
    const p = await panel(cwd, { pollMs: 20, keepAliveMs: 30 });
    const client = await connect(p.port, `/api/journal/stream?token=${encodeURIComponent(p.server.token)}`);
    await client.waitFor(/: keep-alive/);
    client.req.destroy();
    await client.closed;
  });

  it('server close() resolves while a client is still connected, and stops its timers', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd, { pollMs: 20 });
    const timers = trackIntervals();
    const client = await connect(p.port, `/api/journal/stream?token=${encodeURIComponent(p.server.token)}`);
    await client.waitFor(/: open/);
    // The poll and the keep-alive.
    expect(timers.live()).toBe(2);

    await p.server.close();
    await client.closed;
    expect(timers.live()).toBe(0);
    timers.restore();
  });

  it('stops its timers when the client disconnects', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd, { pollMs: 20 });
    const timers = trackIntervals();
    const client = await connect(p.port, `/api/journal/stream?token=${encodeURIComponent(p.server.token)}`);
    await client.waitFor(/: open/);
    expect(timers.live()).toBe(2);
    client.req.destroy();
    await client.closed;
    for (let i = 0; i < 100 && timers.live() !== 0; i++) await new Promise((r) => setTimeout(r, 5));
    expect(timers.live()).toBe(0);
    timers.restore();
  });
});

/**
 * Count the intervals created from now on that have not been cleared, by
 * wrapping the real `setInterval`/`clearInterval` (the stream's timers are
 * unref'd, so `process.getActiveResourcesInfo()` does not see them).
 */
function trackIntervals(): { live(): number; restore(): void } {
  const live = new Set<unknown>();
  const realSet = globalThis.setInterval;
  const realClear = globalThis.clearInterval;
  globalThis.setInterval = ((...args: Parameters<typeof setInterval>) => {
    const handle = realSet(...args);
    live.add(handle);
    return handle;
  }) as typeof setInterval;
  globalThis.clearInterval = ((handle: Parameters<typeof clearInterval>[0]) => {
    live.delete(handle);
    realClear(handle);
  }) as typeof clearInterval;
  const restore = (): void => {
    globalThis.setInterval = realSet;
    globalThis.clearInterval = realClear;
  };
  restores.push(restore);
  return { live: () => live.size, restore };
}

const restores: Array<() => void> = [];
afterEach(() => {
  for (const r of restores.splice(0)) r();
});
