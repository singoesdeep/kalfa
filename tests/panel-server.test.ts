import { afterEach, describe, expect, it } from 'vitest';
import { execFileSync, spawn, spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createRequire } from 'node:module';
import { request } from 'node:http';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { buildProgram } from '../src/cli/program.js';
import { routes as dataRoutes } from '../src/panel/data.js';
import { routes as jobRoutes } from '../src/panel/jobs.js';
import { buildRoutes } from '../src/panel/app.js';
import { runPanelCommand } from '../src/panel/command.js';
import { sse, type PanelContext } from '../src/panel/route.js';
import { DEFAULT_UI_DIR, createPanelServer, type PanelServer } from '../src/panel/server.js';
import { VERSION } from '../src/version.js';
import { raw } from './panel-http.js';

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const UI_SRC = join(ROOT, 'internal', 'panelui', 'ui');

const temps: string[] = [];
const temp = (prefix: string): string => {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  temps.push(dir);
  return dir;
};
const servers: PanelServer[] = [];

afterEach(async () => {
  for (const s of servers.splice(0)) await s.close();
  for (const dir of temps.splice(0)) rmSync(dir, { recursive: true, force: true });
});

const gitRepo = (): string => {
  const dir = temp('kalfa-panel-repo-');
  execFileSync('git', ['init', '-q'], { cwd: dir, stdio: 'ignore' });
  return dir;
};

describe('panel server', () => {
  it('serves the shipped UI from next to its own module, and ping through fetch', async () => {
    expect(DEFAULT_UI_DIR.replace(/[\\/]+$/, '')).toBe(UI_SRC);
    const cwd = temp('kalfa-panel-cwd-');
    const server = createPanelServer({ cwd, port: 0 });
    servers.push(server);
    const port = await server.listen();
    expect(server.address()?.address).toBe('127.0.0.1');

    const page = await fetch(`http://127.0.0.1:${port}/`);
    expect(page.status).toBe(200);
    expect(page.headers.get('content-type')).toBe('text/html; charset=utf-8');
    expect(await page.text()).toContain('/js/main.js');

    const js = await fetch(`http://127.0.0.1:${port}/js/main.js`);
    expect(js.headers.get('content-type')).toBe('text/javascript; charset=utf-8');

    const ping = await fetch(`http://127.0.0.1:${port}/api/ping`, { headers: { 'x-kalfa-token': server.token } });
    expect(ping.status).toBe(200);
    expect(await ping.json()).toEqual({ ok: true, version: VERSION, cwd });
  });

  it('makes a token of at least 128 bits, different on every launch', () => {
    const a = createPanelServer({ cwd: ROOT, port: 0 }).token;
    const b = createPanelServer({ cwd: ROOT, port: 0 }).token;
    expect(a).not.toBe(b);
    expect(Buffer.from(a, 'base64url').length).toBeGreaterThanOrEqual(16);
  });

  it('close() resolves with an event stream still open, and runs registered cleanups', async () => {
    let cleaned = 0;
    let streamClosed = false;
    const server = createPanelServer({
      cwd: ROOT,
      port: 0,
      routes: (ctx: PanelContext) => {
        ctx.onClose(() => void (cleaned += 1));
        return [
          {
            method: 'GET',
            path: '/api/forever',
            stream: true,
            handle: () =>
              sse((stream) => {
                stream.keepAlive(10);
                stream.onClose(() => (streamClosed = true));
              }),
          },
        ];
      },
    });
    const port = await server.listen();
    const res = await fetch(`http://127.0.0.1:${port}/api/forever?token=${server.token}`);
    expect(res.status).toBe(200);
    const reader = res.body!.getReader();
    await reader.read();

    await server.close();
    expect(cleaned).toBe(1);
    expect(streamClosed).toBe(true);
    await reader.cancel().catch(() => undefined);
  });

  it('never starts the stream of a handler that resolves after its client disconnected', async () => {
    let entered!: () => void;
    const handlerEntered = new Promise<void>((r) => (entered = r));
    let resolved!: () => void;
    const handlerResolved = new Promise<void>((r) => (resolved = r));
    let started = false;
    const server = createPanelServer({
      cwd: ROOT,
      port: 0,
      routes: () => [
        {
          method: 'GET',
          path: '/api/late',
          stream: true,
          handle: async (req) => {
            entered();
            await new Promise<void>((r) => req.signal.addEventListener('abort', () => r(), { once: true }));
            resolved();
            return sse((stream) => {
              started = true;
              stream.keepAlive(10);
            });
          },
        },
      ],
    });
    servers.push(server);
    const port = await server.listen();

    const client = request({
      host: '127.0.0.1',
      port,
      path: '/api/late',
      headers: { host: `127.0.0.1:${port}`, 'x-kalfa-token': server.token },
      agent: false,
    });
    client.on('error', () => undefined);
    client.end();
    await handlerEntered;
    client.destroy();
    await handlerResolved;
    // Let the server act on the handler's answer.
    await new Promise((r) => setTimeout(r, 50));
    expect(started).toBe(false);
  });

  it('passes path parameters and the query string to a route', async () => {
    const server = createPanelServer({
      cwd: ROOT,
      port: 0,
      routes: () => [
        {
          method: 'GET',
          path: '/api/things/:id/part',
          handle: (req) => ({ kind: 'json', status: 201, body: { id: req.params.id, q: req.query.get('q') } }),
        },
      ],
    });
    servers.push(server);
    const port = await server.listen();
    const res = await raw(port, '/api/things/a%20b/part?q=x', { headers: { 'x-kalfa-token': server.token } });
    expect(res.status).toBe(201);
    expect(JSON.parse(res.body)).toEqual({ id: 'a b', q: 'x' });
  });

  it('gives the route modules the context, and the table includes both', () => {
    const ctx: PanelContext = {
      cwd: ROOT,
      stateDir: '.kalfa',
      version: VERSION,
      spawner: () => {
        throw new Error('no spawning here');
      },
      clock: { now: () => 0 },
      cli: { execPath: process.execPath, execArgv: [], entry: '' },
      onClose: () => undefined,
    };
    const key = (r: { method: string; path: string }): string => `${r.method} ${r.path}`;
    expect(Array.isArray(dataRoutes(ctx))).toBe(true);
    expect(Array.isArray(jobRoutes(ctx))).toBe(true);
    // Wired in: whatever the feature modules grow to, all of it is in the table.
    const table = buildRoutes(ctx).map(key);
    expect(table).toContain('GET /api/ping');
    for (const route of [...dataRoutes(ctx), ...jobRoutes(ctx)]) expect(table).toContain(key(route));
  });
});

describe('the UI shell', () => {
  const files = (dir: string): string[] =>
    readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
      e.isDirectory() ? files(join(dir, e.name)) : [join(dir, e.name)],
    );

  it('has no inline script or style, so the CSP holds', () => {
    const html = readFileSync(join(UI_SRC, 'index.html'), 'utf8');
    for (const tag of html.match(/<script\b[^>]*>/g) ?? []) expect(tag).toMatch(/\bsrc=/);
    expect(html).not.toMatch(/<script\b[^>]*>[^<\s]/);
    expect(html).not.toMatch(/<style\b/);
    expect(html).not.toMatch(/\sstyle=/);
    expect(html).not.toMatch(/\son[a-z]+=/);
  });

  it('uses no innerHTML or eval anywhere in the UI; the shell loads nothing from another host', () => {
    for (const file of files(UI_SRC)) {
      const text = readFileSync(file, 'utf8');
      expect(text, file).not.toMatch(/innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(/);
    }
    // P4 replaced the shell's one stylesheet with the design system's four; every one is checked.
    for (const rel of [
      ['index.html'],
      ['css', 'tokens.css'],
      ['css', 'base.css'],
      ['css', 'components.css'],
      ['css', 'views.css'],
      ['js', 'main.js'],
    ]) {
      const text = readFileSync(join(UI_SRC, ...rel), 'utf8');
      expect(text, rel.join('/')).not.toMatch(/https?:\/\//);
      expect(text, rel.join('/')).not.toMatch(/localStorage/);
    }
  });

  it('performs the token handshake: reads it, strips it from the address bar, sends it as a header', () => {
    const js = readFileSync(join(UI_SRC, 'js', 'main.js'), 'utf8');
    expect(js).toContain("params.get('token')");
    expect(js).toContain('history.replaceState');
    expect(js).toContain("'x-kalfa-token'");
    expect(js).toContain("'/api/ping'");
  });
});

describe('scripts/copy-panel-assets.mjs', () => {
  it('copies the UI and removes a stale file from the destination', () => {
    const base = temp('kalfa-panel-assets-');
    const src = join(base, 'src');
    const dest = join(base, 'dest');
    mkdirSync(join(src, 'css'), { recursive: true });
    writeFileSync(join(src, 'index.html'), '<!doctype html>', 'utf8');
    writeFileSync(join(src, 'css', 'a.css'), 'body{}', 'utf8');
    mkdirSync(join(dest, 'old'), { recursive: true });
    writeFileSync(join(dest, 'stale.js'), 'stale', 'utf8');
    writeFileSync(join(dest, 'old', 'gone.css'), 'gone', 'utf8');

    execFileSync(process.execPath, [join(ROOT, 'scripts', 'copy-panel-assets.mjs'), src, dest], { stdio: 'pipe' });

    expect(readFileSync(join(dest, 'index.html'), 'utf8')).toBe('<!doctype html>');
    expect(readFileSync(join(dest, 'css', 'a.css'), 'utf8')).toBe('body{}');
    expect(existsSync(join(dest, 'stale.js'))).toBe(false);
    expect(existsSync(join(dest, 'old'))).toBe(false);
  });

  it.each([
    ['the source itself', (src: string) => src],
    ['an ancestor of the source', (src: string) => join(src, '..')],
    ['a directory inside the source', (src: string) => join(src, 'css')],
  ])('refuses a destination that is %s and leaves the source intact', (_label, destOf) => {
    const base = temp('kalfa-panel-assets-overlap-');
    const src = join(base, 'ui');
    mkdirSync(join(src, 'css'), { recursive: true });
    writeFileSync(join(src, 'index.html'), '<!doctype html>', 'utf8');
    writeFileSync(join(src, 'css', 'a.css'), 'body{}', 'utf8');

    let status = 0;
    let stderr = '';
    try {
      execFileSync(process.execPath, [join(ROOT, 'scripts', 'copy-panel-assets.mjs'), src, destOf(src)], { stdio: 'pipe' });
    } catch (err) {
      const e = err as { status: number; stderr: Buffer };
      status = e.status;
      stderr = e.stderr.toString('utf8');
    }

    expect(status).toBe(1);
    expect(stderr).toContain('overlaps source');
    expect(readFileSync(join(src, 'index.html'), 'utf8')).toBe('<!doctype html>');
    expect(readFileSync(join(src, 'css', 'a.css'), 'utf8')).toBe('body{}');
  });

  it.each([
    { source: ['alias', 'ui'], destination: ['real'] },
    { source: ['real', 'ui'], destination: ['alias', 'ui', 'missing', 'nested'] },
  ])('refuses overlap through a directory alias ($source -> $destination)', ({ source, destination }) => {
    const base = temp('kalfa-panel-assets-alias-');
    const real = join(base, 'real');
    const src = join(real, 'ui');
    mkdirSync(src, { recursive: true });
    const asset = join(src, 'index.html');
    writeFileSync(asset, '<!doctype html>', 'utf8');
    symlinkSync(real, join(base, 'alias'), process.platform === 'win32' ? 'junction' : 'dir');

    const result = spawnSync(process.execPath, [
      join(ROOT, 'scripts', 'copy-panel-assets.mjs'), join(base, ...source), join(base, ...destination),
    ], { encoding: 'utf8' });

    expect(readFileSync(asset, 'utf8')).toBe('<!doctype html>');
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('overlaps source');
    expect(existsSync(join(src, 'missing'))).toBe(false);
  });

  it('refuses a destination that holds a link traversed to reach the source, keeping both intact', () => {
    const base = temp('kalfa-panel-assets-traversed-');
    const kind = process.platform === 'win32' ? 'junction' : 'dir';
    const real = join(base, 'real');
    const assets = join(base, 'assets');
    mkdirSync(real, { recursive: true });
    mkdirSync(assets, { recursive: true });
    writeFileSync(join(assets, 'index.html'), '<!doctype html>', 'utf8');
    writeFileSync(join(real, 'keep.txt'), 'keep', 'utf8');
    symlinkSync(assets, join(real, 'ui'), kind);
    symlinkSync(real, join(base, 'alias'), kind);

    const result = spawnSync(process.execPath, [
      join(ROOT, 'scripts', 'copy-panel-assets.mjs'), join(base, 'alias', 'ui'), real,
    ], { encoding: 'utf8' });

    expect(result.status).toBe(1);
    expect(result.stderr).toContain('overlaps source');
    expect(readFileSync(join(base, 'alias', 'ui', 'index.html'), 'utf8')).toBe('<!doctype html>');
    expect(readFileSync(join(real, 'keep.txt'), 'utf8')).toBe('keep');
  });

  it.skipIf(process.platform === 'win32')(
    'applies `..` in a link target after following the link before it, keeping destination and source intact',
    () => {
      const base = temp('kalfa-panel-assets-dotdot-');
      const dest = join(base, 'dest');
      const assets = join(base, 'assets');
      mkdirSync(join(dest, 'subdir'), { recursive: true });
      mkdirSync(assets, { recursive: true });
      // The sibling a lexical `pivot/../ui` would name instead of dest/ui.
      mkdirSync(join(base, 'ui'), { recursive: true });
      writeFileSync(join(assets, 'index.html'), '<!doctype html>', 'utf8');
      symlinkSync(assets, join(dest, 'ui'), 'dir');
      symlinkSync(join(dest, 'subdir'), join(base, 'pivot'), 'dir');
      symlinkSync('pivot/../ui', join(base, 'src'), 'dir');

      const result = spawnSync(process.execPath, [
        join(ROOT, 'scripts', 'copy-panel-assets.mjs'), join(base, 'src'), dest,
      ], { encoding: 'utf8' });

      expect(result.status).toBe(1);
      expect(result.stderr).toContain('overlaps source');
      expect(existsSync(join(dest, 'subdir'))).toBe(true);
      expect(readFileSync(join(dest, 'ui', 'index.html'), 'utf8')).toBe('<!doctype html>');
      expect(readFileSync(join(base, 'src', 'index.html'), 'utf8')).toBe('<!doctype html>');
    },
  );

  it.skipIf(process.platform !== 'win32')(
    'refuses a destination whose 8.3 short name the source reaches a junction through, keeping both intact',
    (ctx) => {
      const base = temp('kalfa-panel-assets-short-');
      const dest = join(base, 'destination-with-a-long-name');
      const assets = join(base, 'assets');
      mkdirSync(dest, { recursive: true });
      mkdirSync(assets, { recursive: true });
      writeFileSync(join(assets, 'index.html'), '<!doctype html>', 'utf8');
      writeFileSync(join(dest, 'keep.txt'), 'keep', 'utf8');
      symlinkSync(assets, join(dest, 'ui'), 'junction');
      const shortDest = execFileSync('cmd.exe', ['/d', '/s', '/c', `"for %I in ("${dest}") do @echo %~sI"`], {
        encoding: 'utf8',
        windowsVerbatimArguments: true,
      }).trim();
      const shortName = shortDest.split('\\').pop() ?? '';
      // Volumes with 8.3 names disabled have no alias to take.
      if (shortName === '' || shortName.toLowerCase() === 'destination-with-a-long-name') ctx.skip();
      const src = join(base, shortName, 'ui');
      expect(readFileSync(join(src, 'index.html'), 'utf8')).toBe('<!doctype html>');

      const result = spawnSync(process.execPath, [
        join(ROOT, 'scripts', 'copy-panel-assets.mjs'), src, dest,
      ], { encoding: 'utf8' });

      expect(result.status).toBe(1);
      expect(result.stderr).toContain('overlaps source');
      expect(readFileSync(join(dest, 'keep.txt'), 'utf8')).toBe('keep');
      expect(readFileSync(join(src, 'index.html'), 'utf8')).toBe('<!doctype html>');
    },
  );

  it('is part of npm run build', () => {
    const pkg = JSON.parse(readFileSync(join(ROOT, 'package.json'), 'utf8')) as { scripts: Record<string, string> };
    expect(pkg.scripts.build).toBe('tsc -p tsconfig.json && node scripts/copy-panel-assets.mjs');
  });
});

describe('the commander program', () => {
  it('is importable without parsing process.argv, and has a panel command with --port', () => {
    const program = buildProgram();
    const names = program.commands.map((c) => c.name());
    expect(names).toEqual(
      expect.arrayContaining(['init', 'validate', 'contract', 'doctor', 'status', 'followup', 'stop', 'spec', 'plan', 'run', 'panel']),
    );
    const panel = program.commands.find((c) => c.name() === 'panel')!;
    const port = panel.options.find((o) => o.long === '--port');
    expect(port?.defaultValue).toBe('4517');
    expect(program.version()).toBe(VERSION);
  });

  it('builds a fresh program each time', () => {
    expect(buildProgram()).not.toBe(buildProgram());
  });
});

describe('kalfa panel', () => {
  it('listens on 127.0.0.1, prints the URL with its token, answers ping, and returns 0 when stopped', async () => {
    const cwd = gitRepo();
    const out: string[] = [];
    const controller = new AbortController();
    let server: PanelServer | undefined;
    const done = runPanelCommand({
      cwd,
      port: '0',
      write: (t) => void out.push(t),
      signal: controller.signal,
      onListening: (s) => (server = s),
    });
    await expect.poll(() => server).toBeDefined();

    expect(server!.address()?.address).toBe('127.0.0.1');
    const printed = out.join('');
    const match = /^kalfa panel {2}(http:\/\/127\.0\.0\.1:(\d+)\/\?token=(\S+))\n/.exec(printed);
    expect(match, printed).not.toBeNull();
    expect(printed).toContain('Ctrl-C stops the panel. It does not stop a run.');
    const [, , port, token] = match!;
    expect(Number(port)).toBe(server!.port);
    expect(decodeURIComponent(token!)).toBe(server!.token);

    const ping = await fetch(`http://127.0.0.1:${port}/api/ping`, {
      headers: { 'x-kalfa-token': decodeURIComponent(token!) },
    });
    expect(await ping.json()).toEqual({ ok: true, version: VERSION, cwd });

    controller.abort();
    await expect(done).resolves.toBe(0);
    await expect(fetch(`http://127.0.0.1:${port}/`)).rejects.toThrow();
  });

  it('refuses to start outside a git repository', async () => {
    const out: string[] = [];
    const code = await runPanelCommand({
      cwd: temp('kalfa-panel-norepo-'),
      port: '0',
      write: (t) => void out.push(t),
      signal: AbortSignal.abort(),
    });
    expect(code).toBe(1);
    expect(out.join('')).toMatch(/^kalfa: not a git repository — /);
  });

  it('fails on a port in use, naming the port and suggesting --port', async () => {
    const blocker = createPanelServer({ cwd: ROOT, port: 0 });
    servers.push(blocker);
    const port = await blocker.listen();
    const out: string[] = [];
    const code = await runPanelCommand({
      cwd: gitRepo(),
      port: String(port),
      write: (t) => void out.push(t),
      signal: new AbortController().signal,
    });
    expect(code).toBe(1);
    expect(out.join('')).toContain(`port ${port}`);
    expect(out.join('')).toContain('--port');
  });

  it('refuses a port that is not a number from 0 to 65535', async () => {
    for (const port of ['abc', '-1', '65536', '1.5']) {
      const out: string[] = [];
      const code = await runPanelCommand({ cwd: gitRepo(), port, write: (t) => void out.push(t), signal: AbortSignal.abort() });
      expect(code, port).toBe(1);
      expect(out.join(''), port).toContain('--port');
    }
  });

  // A real Ctrl-C through the CLI entry point. Windows has no SIGINT to send
  // to a child (`kill('SIGINT')` terminates it outright), so this runs on
  // POSIX; the in-process test above covers the same path on both.
  it.skipIf(process.platform === 'win32')('exits 0 on SIGINT through the real CLI', async () => {
    const cwd = gitRepo();
    // `--import tsx` rather than the tsx CLI, so the signal reaches the panel
    // process itself and not a wrapper that relays it.
    const tsx = pathToFileURL(createRequire(import.meta.url).resolve('tsx')).href;
    const child = spawn(process.execPath, ['--import', tsx, join(ROOT, 'src', 'cli', 'main.ts'), 'panel', '--port', '0'], {
      cwd,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    const exited = new Promise<number | null>((resolve) => child.on('exit', (code) => resolve(code)));
    try {
      let stdout = '';
      child.stdout.on('data', (c: Buffer) => (stdout += c.toString()));
      await expect.poll(() => stdout, { timeout: 30_000 }).toMatch(/http:\/\/127\.0\.0\.1:\d+\/\?token=\S+\n/);
      const [, port, token] = /http:\/\/127\.0\.0\.1:(\d+)\/\?token=(\S+)\n/.exec(stdout)!;
      const ping = await fetch(`http://127.0.0.1:${port}/api/ping`, {
        headers: { 'x-kalfa-token': decodeURIComponent(token!) },
      });
      expect(ping.status).toBe(200);
      child.kill('SIGINT');
      await expect(exited).resolves.toBe(0);
    } finally {
      if (child.exitCode === null) child.kill('SIGKILL');
    }
  });
});
