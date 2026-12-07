import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { buildRoutes } from '../src/panel/app.js';
import { json, sse, type Route } from '../src/panel/route.js';
import { SECURITY_HEADERS, tokenMatches } from '../src/panel/security.js';
import { createPanelServer, type PanelServer } from '../src/panel/server.js';
import { raw, rawSocket } from './panel-http.js';

/**
 * docs/PANEL.md P1 "Security": every rule, each through a real HTTP request
 * to a server listening on 127.0.0.1, port 0.
 */

const TOKEN = 'test-token-0123456789abcdef0123456789';
const EXPECTATION_ADR = 'docs/adr/0039-node-pre-handler-answers-go-through-the-panel-admission-checks.md';

let base: string;
let ui: string;
let server: PanelServer;
let port: number;

beforeAll(async () => {
  base = mkdtempSync(join(tmpdir(), 'kalfa-panel-sec-'));
  ui = join(base, 'ui');
  mkdirSync(join(ui, 'css'), { recursive: true });
  writeFileSync(join(ui, 'index.html'), '<!doctype html><title>ui</title>', 'utf8');
  writeFileSync(join(ui, 'css', 'a.css'), 'body{}', 'utf8');
  writeFileSync(join(ui, 'notes.txt'), 'not a served type', 'utf8');
  mkdirSync(join(base, 'docs', 'adr'), { recursive: true });
  copyFileSync(new URL(`../${EXPECTATION_ADR}`, import.meta.url), join(base, EXPECTATION_ADR));
  // Outside the UI directory: must never be served.
  writeFileSync(join(base, 'secret.json'), '{"secret":"SECRET-OUTSIDE-UI"}', 'utf8');

  server = createPanelServer({
    cwd: base,
    port: 0,
    token: TOKEN,
    uiDir: ui,
    routes: (ctx): Route[] => [
      ...buildRoutes(ctx),
      { method: 'POST', path: '/api/echo', handle: (req) => json({ got: req.body ?? null }) },
      {
        method: 'GET',
        path: '/api/events',
        stream: true,
        handle: () =>
          sse((stream) => {
            stream.send('hello', { n: 1 });
            stream.close();
          }),
      },
      // A stream and an ordinary handler on one path: only the stream takes ?token=.
      {
        method: 'GET',
        path: '/api/shared',
        stream: true,
        handle: () =>
          sse((stream) => {
            stream.send('shared', { n: 1 });
            stream.close();
          }),
      },
      { method: 'POST', path: '/api/shared', handle: (req) => json({ posted: req.body ?? null }) },
    ],
  });
  port = await server.listen();
});

afterAll(async () => {
  await server.close();
  rmSync(base, { recursive: true, force: true });
});

const auth = { 'x-kalfa-token': TOKEN };

describe('panel security: loopback only', () => {
  it('listens on 127.0.0.1 and nowhere else', () => {
    expect(server.address()?.address).toBe('127.0.0.1');
    expect(server.url).toMatch(new RegExp(`^http://127\\.0\\.0\\.1:${port}/\\?token=`));
  });
});

describe('panel security: the per-launch token', () => {
  it('refuses /api without a token with 401 and a JSON error', async () => {
    const res = await raw(port, '/api/ping');
    expect(res.status).toBe(401);
    expect(JSON.parse(res.body)).toEqual({ error: { code: 'unauthorized', message: expect.any(String) } });
  });

  it('refuses a wrong token, including one that is a prefix of the right one', async () => {
    expect((await raw(port, '/api/ping', { headers: { 'x-kalfa-token': 'wrong' } })).status).toBe(401);
    expect((await raw(port, '/api/ping', { headers: { 'x-kalfa-token': TOKEN.slice(0, -1) } })).status).toBe(401);
    expect((await raw(port, '/api/ping', { headers: { 'x-kalfa-token': `${TOKEN}x` } })).status).toBe(401);
  });

  it('answers ping with the right token in the header', async () => {
    const res = await raw(port, '/api/ping', { headers: auth });
    expect(res.status).toBe(200);
    expect(JSON.parse(res.body)).toEqual({ ok: true, version: expect.any(String), cwd: base });
  });

  it('does not accept ?token= on an ordinary endpoint', async () => {
    const res = await raw(port, `/api/ping?token=${TOKEN}`);
    expect(res.status).toBe(401);
  });

  it('accepts ?token= on a server-sent-event endpoint, and only the right one', async () => {
    expect((await raw(port, '/api/events?token=nope')).status).toBe(401);
    const res = await raw(port, `/api/events?token=${TOKEN}`);
    expect(res.status).toBe(200);
    expect(res.headers['content-type']).toMatch(/^text\/event-stream/);
    expect(res.body).toContain('event: hello\ndata: {"n":1}\n\n');
  });

  it('accepts ?token= only for the stream route the method selects, not for a POST sharing its path', async () => {
    const stream = await raw(port, `/api/shared?token=${TOKEN}`);
    expect(stream.status).toBe(200);
    expect(stream.body).toContain('event: shared\n');

    const post = await raw(port, `/api/shared?token=${TOKEN}`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: '{"a":1}',
    });
    expect(post.status).toBe(401);
    expect(JSON.parse(post.body)).toEqual({ error: { code: 'unauthorized', message: expect.any(String) } });

    const withHeader = await raw(port, '/api/shared', {
      method: 'POST',
      headers: { ...auth, 'content-type': 'application/json' },
      body: '{"a":1}',
    });
    expect(withHeader.status).toBe(200);
    expect(JSON.parse(withHeader.body)).toEqual({ posted: { a: 1 } });
  });

  it('refuses an unknown /api path without the token with 401, not 404', async () => {
    expect((await raw(port, '/api/nope')).status).toBe(401);
    expect((await raw(port, '/api/nope', { headers: auth })).status).toBe(404);
  });

  it('serves static files without a token', async () => {
    const res = await raw(port, '/');
    expect(res.status).toBe(200);
    expect(res.body).toContain('<title>ui</title>');
  });

  it('compares tokens of any length without throwing', () => {
    expect(tokenMatches(TOKEN, TOKEN)).toBe(true);
    expect(tokenMatches(TOKEN, '')).toBe(false);
    expect(tokenMatches(TOKEN, undefined)).toBe(false);
    expect(tokenMatches(TOKEN, 'x'.repeat(1000))).toBe(false);
  });
});

describe('panel security: Host check', () => {
  it('accepts 127.0.0.1:<port> and localhost:<port>', async () => {
    expect((await raw(port, '/api/ping', { headers: { ...auth, host: `127.0.0.1:${port}` } })).status).toBe(200);
    expect((await raw(port, '/api/ping', { headers: { ...auth, host: `localhost:${port}` } })).status).toBe(200);
  });

  it.each([
    ['a foreign name', (p: number) => `evil.example:${p}`],
    ['a rebinding name with the right port', (p: number) => `attacker.test:${p}`],
    ['the right name on another port', (p: number) => `127.0.0.1:${p + 1}`],
    ['no port', () => '127.0.0.1'],
    ['localhost with no port', () => 'localhost'],
  ])('refuses %s with 403, for the API and static files alike', async (_label, host) => {
    const api = await raw(port, '/api/ping', { headers: { ...auth, host: host(port) } });
    expect(api.status).toBe(403);
    expect(JSON.parse(api.body).error.code).toBe('forbidden_host');
    const file = await raw(port, '/index.html', { headers: { host: host(port) } });
    expect(file.status).toBe(403);
  });
});

describe('panel security: Origin check', () => {
  it('accepts the panel’s own origin and a request with no Origin', async () => {
    expect((await raw(port, '/api/ping', { headers: { ...auth, origin: `http://127.0.0.1:${port}` } })).status).toBe(200);
    expect(
      (await raw(port, '/api/ping', { headers: { ...auth, host: `localhost:${port}`, origin: `http://localhost:${port}` } }))
        .status,
    ).toBe(200);
  });

  it.each([
    ['Host 127.0.0.1, Origin localhost', (p: number) => `127.0.0.1:${p}`, (p: number) => `http://localhost:${p}`],
    ['Host localhost, Origin 127.0.0.1', (p: number) => `localhost:${p}`, (p: number) => `http://127.0.0.1:${p}`],
  ])('refuses an Origin that is not the origin of the request’s own Host (%s) with 403', async (_label, host, origin) => {
    const res = await raw(port, '/api/ping', { headers: { ...auth, host: host(port), origin: origin(port) } });
    expect(res.status).toBe(403);
    expect(JSON.parse(res.body).error.code).toBe('forbidden_origin');
  });

  it.each([
    'https://evil.example',
    'null',
    'http://127.0.0.1:1',
  ])('refuses Origin %s with 403', async (origin) => {
    const res = await raw(port, '/api/ping', { headers: { ...auth, origin } });
    expect(res.status).toBe(403);
    expect(JSON.parse(res.body).error.code).toBe('forbidden_origin');
  });

  it('refuses a foreign-origin POST before it reaches the route', async () => {
    const res = await raw(port, '/api/echo', {
      method: 'POST',
      headers: { ...auth, origin: 'https://evil.example', 'content-type': 'application/json' },
      body: '{"a":1}',
    });
    expect(res.status).toBe(403);
  });
});

describe('panel security: headers on every response', () => {
  const expectHeaders = (headers: Record<string, string | string[] | undefined>): void => {
    expect(headers['content-security-policy']).toBe(
      "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
    );
    expect(headers['x-content-type-options']).toBe('nosniff');
    expect(headers['referrer-policy']).toBe('no-referrer');
  };

  it('matches the values docs/PANEL.md gives', () => {
    expect(SECURITY_HEADERS['Content-Security-Policy']).toBe(
      "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
    );
  });

  it.each([
    ['a static file (200)', () => raw(port, '/'), 200],
    ['a missing static file (404)', () => raw(port, '/nope.html'), 404],
    ['an API answer (200)', () => raw(port, '/api/ping', { headers: auth }), 200],
    ['a missing token (401)', () => raw(port, '/api/ping'), 401],
    ['a forged Host (403)', () => raw(port, '/', { headers: { host: 'evil.example' } }), 403],
    ['a foreign Origin (403)', () => raw(port, '/api/ping', { headers: { ...auth, origin: 'https://x.example' } }), 403],
    ['an event stream (200)', () => raw(port, `/api/events?token=${TOKEN}`), 200],
    [
      'malformed JSON (400)',
      () =>
        raw(port, '/api/echo', {
          method: 'POST',
          headers: { ...auth, 'content-type': 'application/json' },
          body: '{',
        }),
      400,
    ],
  ])('on %s', async (_label, send, status) => {
    const res = await send();
    expect(res.status).toBe(status);
    expectHeaders(res.headers);
  });
});

describe('panel security: requests Node would answer itself', () => {
  const expectPolicy = (res: { headers: Record<string, string | string[] | undefined> }): void => {
    for (const [name, value] of Object.entries(SECURITY_HEADERS)) expect(res.headers[name.toLowerCase()]).toBe(value);
    expect(res.headers['cache-control']).toBe('no-store');
    expect(res.headers['content-type']).toBe('application/json; charset=utf-8');
  };

  it.each([
    [
      'an HTTP/1.1 request to the API with no Host header',
      () => rawSocket(port, `GET /api/ping HTTP/1.1\r\nx-kalfa-token: ${TOKEN}\r\nConnection: close\r\n\r\n`),
      403,
      'forbidden_host',
    ],
    [
      'an HTTP/1.1 request for a static file with no Host header',
      () => rawSocket(port, 'GET / HTTP/1.1\r\nConnection: close\r\n\r\n'),
      403,
      'forbidden_host',
    ],
    [
      'an unsupported Expect header',
      () => raw(port, '/api/ping', { headers: { ...auth, expect: 'x-unsupported' } }),
      417,
      'expectation_failed',
    ],
  ])('answers %s with the panel’s own status, headers and JSON error', async (_label, send, status, code) => {
    const res = await send();
    expect(res.status).toBe(status);
    expectPolicy(res);
    expect(JSON.parse(res.body)).toEqual({ error: { code, message: expect.any(String) } });
  });

  it('documents the panel 417 for unsupported expectations as an option under RFC 9110', async () => {
    const res = await raw(port, '/', { headers: { expect: 'x-unsupported' } });
    expect(res.status).toBe(417);
    expectPolicy(res);
    expect(JSON.parse(res.body).error.code).toBe('expectation_failed');

    const doc = await raw(port, `/api/docs/file?root=repo&path=${encodeURIComponent(EXPECTATION_ADR)}`, { headers: auth });
    expect(doc.status).toBe(200);
    const adr = JSON.parse(doc.body).text.replace(/\s+/g, ' ');
    const rfc = 'https://www.rfc-editor.org/rfc/rfc9110.html#section-10.1.1';
    expect(adr).toContain(`[RFC 9110 §10.1.1](${rfc}) permits a \`${res.status}\` response`);
    expect(adr).toContain(`The panel returns \`${res.status}\` to tell clients that their expectation could not be met.`);
  });

  it('applies the Host and Origin checks before answering an unsupported Expect header', async () => {
    const host = await raw(port, '/api/ping', { headers: { ...auth, host: 'evil.example', expect: 'x-unsupported' } });
    expect(host.status).toBe(403);
    expectPolicy(host);
    expect(JSON.parse(host.body).error.code).toBe('forbidden_host');

    const origin = await raw(port, '/api/ping', {
      headers: { ...auth, origin: 'https://evil.example', expect: 'x-unsupported' },
    });
    expect(origin.status).toBe(403);
    expect(JSON.parse(origin.body).error.code).toBe('forbidden_origin');
  });

  it('still serves a request that sends Expect: 100-continue', async () => {
    const res = await raw(port, '/api/echo', {
      method: 'POST',
      headers: { ...auth, 'content-type': 'application/json', expect: '100-continue' },
      body: '{"a":1}',
    });
    expect(res.status).toBe(200);
    expect(JSON.parse(res.body)).toEqual({ got: { a: 1 } });
  });
});

describe('panel security: static path traversal', () => {
  it.each([
    '/../secret.json',
    '/css/../../secret.json',
    '/%2e%2e/secret.json',
    '/%2E%2E/secret.json',
    '/css/%2e%2e/%2e%2e/secret.json',
    '/%2e%2e%2fsecret.json',
    '/..%2fsecret.json',
    '/..%5csecret.json',
    '/..\\secret.json',
    '/css\\..\\..\\secret.json',
    '/%5c..%5csecret.json',
    '//etc/passwd',
    '/%2fetc%2fpasswd',
    '/C:/Windows/win.ini',
    '/C:%5cWindows%5cwin.ini',
    `/${encodeURIComponent(join(tmpdir(), 'x'))}`,
    '/css/%00a.css',
    '/%',
    '/./index.html',
  ])('answers %s with 404 and nothing from outside the UI directory', async (path) => {
    const res = await raw(port, path);
    expect(res.status).toBe(404);
    expect(res.body).not.toContain('SECRET-OUTSIDE-UI');
  });

  it('serves a file inside, with its content type and no caching', async () => {
    const res = await raw(port, '/css/a.css');
    expect(res.status).toBe(200);
    expect(res.headers['content-type']).toBe('text/css; charset=utf-8');
    expect(res.headers['cache-control']).toBe('no-store');
  });

  it('does not serve a file whose type is not on the list', async () => {
    expect((await raw(port, '/notes.txt')).status).toBe(404);
  });

  it('serves the absolute path of a file that exists inside the UI only through the UI path', async () => {
    // The absolute path of a real file, as a request target, is 404.
    const res = await raw(port, `/${join(ui, 'index.html').replace(/\\/g, '/')}`);
    expect(res.status).toBe(404);
  });
});

describe('panel security: request bodies', () => {
  // docs/PANEL.md's limit, owned by the test: deriving it from the server's
  // constant would let a changed limit pass.
  const SPEC_BODY_LIMIT = 1_048_576;
  const post = (body: string | Buffer, contentType = 'application/json') =>
    raw(port, '/api/echo', { method: 'POST', headers: { ...auth, 'content-type': contentType }, body });

  it('parses a JSON body and hands it to the route', async () => {
    const res = await post('{"a":[1,2]}');
    expect(res.status).toBe(200);
    expect(JSON.parse(res.body)).toEqual({ got: { a: [1, 2] } });
  });

  it('refuses a body over 1 MB with 413 as a JSON error', async () => {
    const big = Buffer.alloc(SPEC_BODY_LIMIT + 1, 0x20);
    const res = await post(big);
    expect(res.status).toBe(413);
    expect(JSON.parse(res.body)).toEqual({ error: { code: 'payload_too_large', message: expect.any(String) } });
  });

  it('accepts a body of exactly 1 MB', async () => {
    const payload = `"${'a'.repeat(SPEC_BODY_LIMIT - 2)}"`;
    expect(Buffer.byteLength(payload)).toBe(SPEC_BODY_LIMIT);
    expect((await post(payload)).status).toBe(200);
  });

  it('refuses malformed JSON with 400 as a JSON error', async () => {
    const res = await post('{"a": ');
    expect(res.status).toBe(400);
    expect(JSON.parse(res.body)).toEqual({ error: { code: 'bad_json', message: expect.any(String) } });
  });

  it('refuses a POST that is not content-type: application/json', async () => {
    const res = await post('a=1', 'application/x-www-form-urlencoded');
    expect(res.status).toBe(415);
    expect(JSON.parse(res.body).error.code).toBe('unsupported_media_type');
  });

  it('refuses a state-changing method on a GET route', async () => {
    const res = await raw(port, '/api/ping', {
      method: 'POST',
      headers: { ...auth, 'content-type': 'application/json' },
      body: '{}',
    });
    expect(res.status).toBe(405);
  });
});
