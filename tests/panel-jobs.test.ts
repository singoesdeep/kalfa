import { afterEach, describe, expect, it, vi } from 'vitest';
import { execFileSync, spawn, type ChildProcess, type SpawnOptions } from 'node:child_process';
import { EventEmitter } from 'node:events';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeSync } from 'node:fs';
import { request, ServerResponse, type IncomingMessage } from 'node:http';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { basename, dirname, join } from 'node:path';
import { PassThrough } from 'node:stream';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { buildProgram } from '../src/cli/program.js';
import type { CatalogCommand } from '../src/panel/commands.js';
import { AUTONOMY_CONTRACT } from '../src/prompts/contract.js';
import {
  MAX_FINISHED_JOBS,
  MAX_OUTPUT_BYTES,
  MAX_SSE_PENDING_BYTES,
  type JobView,
  type OutputChunk,
} from '../src/panel/jobs.js';
import type { CliInvocation, Spawner } from '../src/panel/route.js';
import { createPanelServer, type PanelServer } from '../src/panel/server.js';
import { raw } from './panel-http.js';

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const MAIN_TS = join(ROOT, 'src', 'cli', 'main.ts');
const TSX = pathToFileURL(createRequire(import.meta.url).resolve('tsx')).href;
/** Never run: every spawn in this file goes through a spawner the test controls. */
const FAKE_CLI: CliInvocation = { execPath: 'kalfa-node', execArgv: ['--fake-flag'], entry: 'kalfa-entry.js' };

const temps: string[] = [];
const temp = (): string => {
  const dir = mkdtempSync(join(tmpdir(), 'kalfa-panel-jobs-'));
  temps.push(dir);
  return dir;
};
const servers: PanelServer[] = [];

afterEach(async () => {
  for (const s of servers.splice(0)) await s.close();
  for (const dir of temps.splice(0)) rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
});

interface SpawnCall {
  command: string;
  args: readonly string[];
  options: SpawnOptions;
}

/** A spawner that records every call and hands it to `make`. */
function recording(make: (call: SpawnCall) => ChildProcess): { spawner: Spawner; calls: SpawnCall[] } {
  const calls: SpawnCall[] = [];
  const spawner: Spawner = (command, args, options) => {
    const call = { command, args, options };
    calls.push(call);
    return make(call);
  };
  return { spawner, calls };
}

/** Spawn a `node -e` script this test wrote, whatever the job's argv says, with the job's own options. */
const script = (source: string) => (call: SpawnCall): ChildProcess =>
  spawn(process.execPath, ['-e', source], call.options);

interface FakeChild extends EventEmitter {
  pid: number | undefined;
  stdin: PassThrough | null;
  stdout: PassThrough | null;
  stderr: PassThrough | null;
  unrefCalled: boolean;
  unref(): void;
  kill(): boolean;
  /** End the fake process: `exit`, then `close` once its pipes have ended. */
  end(code: number): void;
}

/** No pid, so nothing — not even the panel's shutdown — can kill a real process by mistake. */
function fakeChild(options: SpawnOptions): FakeChild {
  const stdio = Array.isArray(options.stdio) ? options.stdio : [];
  const piped = (i: number): PassThrough | null => (stdio[i] === 'pipe' ? new PassThrough() : null);
  const child = Object.assign(new EventEmitter(), {
    pid: undefined as number | undefined,
    stdin: piped(0),
    stdout: piped(1),
    stderr: piped(2),
    unrefCalled: false,
    unref() {
      child.unrefCalled = true;
    },
    kill: () => true,
    end(code: number) {
      child.emit('exit', code, null);
      child.stdout?.end();
      child.stderr?.end();
      setImmediate(() => child.emit('close', code, null));
    },
  });
  return child;
}

async function start(opts: { spawner: Spawner; cli?: CliInvocation; cwd?: string; now?: number }): Promise<{
  server: PanelServer;
  port: number;
  cwd: string;
}> {
  const cwd = opts.cwd ?? temp();
  const server = createPanelServer({
    cwd,
    port: 0,
    spawner: opts.spawner,
    cli: opts.cli ?? FAKE_CLI,
    ...(opts.now !== undefined ? { clock: { now: () => opts.now! } } : {}),
  });
  servers.push(server);
  const port = await server.listen();
  return { server, port, cwd };
}

async function api(
  server: PanelServer,
  method: 'GET' | 'POST',
  path: string,
  body?: unknown,
): Promise<{ status: number; json: any }> {
  const res = await raw(server.port, path, {
    method,
    headers: {
      'x-kalfa-token': server.token,
      ...(method === 'POST' ? { 'content-type': 'application/json' } : {}),
    },
    ...(method === 'POST' ? { body: JSON.stringify(body ?? {}) } : {}),
  });
  return { status: res.status, json: res.body ? JSON.parse(res.body) : undefined };
}

async function until<T>(what: string, fn: () => T | undefined | false | Promise<T | undefined | false>, ms = 30_000): Promise<T> {
  const deadline = Date.now() + ms;
  for (;;) {
    const value = await fn();
    if (value) return value;
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`);
    await new Promise((r) => setTimeout(r, 25));
  }
}

interface SseEvent {
  event: string;
  data: any;
}

/** A raw SSE client: collects every event until the server ends the stream. */
function openStream(server: PanelServer, jobId: string): { events: SseEvent[]; ended: Promise<void>; close(): void } {
  const events: SseEvent[] = [];
  let close = (): void => undefined;
  const ended = new Promise<void>((resolve, reject) => {
    const req = request(
      {
        host: '127.0.0.1',
        port: server.port,
        path: `/api/jobs/${jobId}/stream?token=${encodeURIComponent(server.token)}`,
        headers: { host: `127.0.0.1:${server.port}` },
        agent: false,
      },
      (res) => {
        let buffer = '';
        res.setEncoding('utf8');
        res.on('data', (text: string) => {
          buffer += text;
          let at: number;
          while ((at = buffer.indexOf('\n\n')) !== -1) {
            const frame = buffer.slice(0, at);
            buffer = buffer.slice(at + 2);
            let event = 'message';
            const data: string[] = [];
            for (const line of frame.split('\n')) {
              if (line.startsWith('event: ')) event = line.slice(7);
              else if (line.startsWith('data: ')) data.push(line.slice(6));
            }
            if (data.length > 0) events.push({ event, data: JSON.parse(data.join('\n')) });
          }
        });
        res.on('end', () => resolve());
        res.on('error', reject);
      },
    );
    req.on('error', (err) => (events.some((e) => e.event === 'exit') ? resolve() : reject(err)));
    req.end();
    close = () => req.destroy();
  });
  return { events, ended, close };
}

const textOf = (events: SseEvent[], stream?: string): string =>
  events
    .filter((e) => e.event === 'output' && (!stream || (e.data as OutputChunk).stream === stream))
    .map((e) => (e.data as OutputChunk).text)
    .join('');

const outputOf = (job: JobView): string => (job.output ?? []).map((c) => c.text).join('');

const neverShell = (calls: SpawnCall[]): void => {
  expect(calls.length).toBeGreaterThan(0);
  for (const call of calls) {
    expect(call.options.shell).toBe(false);
    expect(call.options.windowsHide).toBe(true);
  }
};

describe('jobs through the real CLI', () => {
  it('runs `contract` in a temp repository and streams the contract, then exit 0', async () => {
    const { spawner, calls } = recording((call) => spawn(call.command, call.args, call.options));
    const cli: CliInvocation = { execPath: process.execPath, execArgv: ['--import', TSX], entry: MAIN_TS };
    const repo = temp();
    execFileSync('git', ['init', '-q'], { cwd: repo, stdio: 'ignore' });
    const { server, cwd } = await start({ spawner, cli, cwd: repo });

    const res = await api(server, 'POST', '/api/jobs', { command: 'contract' });
    expect(res.status).toBe(201);
    const job = res.json.job as JobView;
    expect(job.command).toBe('contract');
    expect(job.argv).toEqual(['contract']);

    const stream = openStream(server, job.id);
    await stream.ended;
    const exit = stream.events.at(-1)!;
    expect(exit.event).toBe('exit');
    expect(exit.data.exitCode).toBe(0);
    expect(exit.data.status).toBe('exited');
    expect(textOf(stream.events, 'stdout')).toContain(AUTONOMY_CONTRACT);

    expect(calls).toHaveLength(1);
    expect(calls[0]!.command).toBe(process.execPath);
    expect(calls[0]!.args).toEqual(['--import', TSX, MAIN_TS, 'contract']);
    expect(calls[0]!.options.cwd).toBe(cwd);
    neverShell(calls);
  });
});

describe('job output, input and cancellation', () => {
  it('replays output produced before the client connected, then follows new output', async () => {
    const { spawner, calls } = recording(
      script(`
        process.stdout.write('first burst\\n');
        process.stdin.once('data', () => { process.stdout.write('second burst\\n'); process.exit(0); });
      `),
    );
    const { server } = await start({ spawner });
    const { json } = await api(server, 'POST', '/api/jobs', { command: 'spec', values: { goal: 'a thing' } });
    const id = (json.job as JobView).id;

    // The first burst is out before anyone is listening.
    await until('the first burst', async () =>
      outputOf((await api(server, 'GET', `/api/jobs/${id}`)).json.job).includes('first burst'),
    );

    const stream = openStream(server, id);
    await until('the replay', () => textOf(stream.events).includes('first burst'));
    expect(textOf(stream.events)).not.toContain('second burst');

    // Now the child prints its second burst, live.
    expect((await api(server, 'POST', `/api/jobs/${id}/input`, { text: 'go' })).status).toBe(200);
    await stream.ended;
    const text = textOf(stream.events, 'stdout');
    expect(text.indexOf('first burst')).toBeLessThan(text.indexOf('second burst'));
    expect(stream.events.at(-1)!.event).toBe('exit');
    expect(stream.events.at(-1)!.data.exitCode).toBe(0);
    neverShell(calls);
  });

  it("delivers a line to the child's stdin", async () => {
    const { spawner, calls } = recording(
      script(`
        let buf = '';
        process.stdin.setEncoding('utf8');
        process.stdin.on('data', (d) => {
          buf += d;
          let i;
          while ((i = buf.indexOf('\\n')) !== -1) {
            const line = buf.slice(0, i); buf = buf.slice(i + 1);
            process.stdout.write('echo:' + line + '\\n');
            if (line === 'quit') process.exit(3);
          }
        });
      `),
    );
    const { server } = await start({ spawner });
    const { json } = await api(server, 'POST', '/api/jobs', { command: 'plan', values: { goal: 'x' } });
    const job = json.job as JobView;
    expect(job.acceptsInput).toBe(true);
    expect(calls[0]!.options.stdio).toEqual(['pipe', 'pipe', 'pipe']);

    expect((await api(server, 'POST', `/api/jobs/${job.id}/input`, { text: 'hello there' })).status).toBe(200);
    await until('the echo', async () =>
      outputOf((await api(server, 'GET', `/api/jobs/${job.id}`)).json.job).includes('echo:hello there'),
    );
    // One line per request: a line break inside would answer two questions at once.
    expect((await api(server, 'POST', `/api/jobs/${job.id}/input`, { text: 'a\nb' })).status).toBe(400);
    expect((await api(server, 'POST', `/api/jobs/${job.id}/input`, { text: 'quit' })).status).toBe(200);

    const done = await until('the exit', async () => {
      const j = (await api(server, 'GET', `/api/jobs/${job.id}`)).json.job as JobView;
      return j.status !== 'running' && j;
    });
    expect(done.exitCode).toBe(3);
    // What was sent is part of the record, tagged as stdin.
    expect(done.output!.filter((c) => c.stream === 'stdin').map((c) => c.text)).toEqual(['hello there\n', 'quit\n']);
    expect((await api(server, 'POST', `/api/jobs/${job.id}/input`, { text: 'late' })).status).toBe(409);
    neverShell(calls);
  });

  it('refuses input to a job that does not read stdin', async () => {
    const children: FakeChild[] = [];
    const { spawner } = recording((call) => {
      const c = fakeChild(call.options);
      children.push(c);
      return c as unknown as ChildProcess;
    });
    const { server } = await start({ spawner });
    const { json } = await api(server, 'POST', '/api/jobs', { command: 'validate' });
    expect(json.job.acceptsInput).toBe(false);
    const res = await api(server, 'POST', `/api/jobs/${json.job.id}/input`, { text: 'hi' });
    expect(res.status).toBe(409);
    expect(res.json.error.code).toBe('no_input');
    // --no-interview: nothing will ever read stdin, so it is not piped.
    children[0]!.end(0);
    const spec = await api(server, 'POST', '/api/jobs', { command: 'spec', values: { goal: 'g', noInterview: true } });
    expect(spec.json.job.acceptsInput).toBe(false);
    children[1]!.end(0);
  });

  it('cancels a long-running child and records that it was cancelled', async () => {
    const { spawner, calls } = recording(
      script(`process.stdout.write('ready\\n'); setInterval(() => {}, 1000);`),
    );
    const { server } = await start({ spawner });
    const { json } = await api(server, 'POST', '/api/jobs', { command: 'contract' });
    const id = (json.job as JobView).id;
    await until('ready', async () => outputOf((await api(server, 'GET', `/api/jobs/${id}`)).json.job).includes('ready'));

    const stream = openStream(server, id);
    const res = await api(server, 'POST', `/api/jobs/${id}/cancel`, {});
    expect(res.status).toBe(200);
    expect(res.json.job.cancelled).toBe(true);

    await stream.ended;
    const exit = stream.events.at(-1)!;
    expect(exit.event).toBe('exit');
    expect(exit.data.status).toBe('cancelled');
    expect(exit.data.cancelled).toBe(true);
    expect(exit.data.endedAt).not.toBeNull();
    expect((await api(server, 'POST', `/api/jobs/${id}/cancel`, {})).status).toBe(409);
    neverShell(calls);
  });
});

describe('dangerous and concurrent jobs', () => {
  const fakes = (): { spawner: Spawner; calls: SpawnCall[]; children: FakeChild[] } => {
    const children: FakeChild[] = [];
    const { spawner, calls } = recording((call) => {
      const c = fakeChild(call.options);
      children.push(c);
      return c as unknown as ChildProcess;
    });
    return { spawner, calls, children };
  };

  it('refuses a real run without confirm: true, and starts it detached into .kalfa/panel/ with it', async () => {
    const children: FakeChild[] = [];
    const { spawner, calls } = recording((call) => {
      const c = fakeChild(call.options);
      c.pid = 4242;
      // The detached child's stdout and stderr are the log file's descriptor.
      const stdio = call.options.stdio as unknown[];
      writeSync(stdio[1] as number, 'run says hi\n');
      children.push(c);
      return c as unknown as ChildProcess;
    });
    const now = Date.UTC(2026, 11, 4, 17, 10, 53, 123);
    const { server, cwd } = await start({ spawner, now });

    const refused = await api(server, 'POST', '/api/jobs', { command: 'run', values: {} });
    expect(refused.status).toBe(409);
    expect(refused.json.error.code).toBe('confirmation_required');
    expect((await api(server, 'POST', '/api/jobs', { command: 'run', confirm: 'yes' })).status).toBe(400);
    expect(calls).toHaveLength(0);

    const res = await api(server, 'POST', '/api/jobs', { command: 'run', values: { verbose: true }, confirm: true });
    expect(res.status).toBe(201);
    const job = res.json.job as JobView;
    expect(calls).toHaveLength(1);
    const call = calls[0]!;
    expect(call.command).toBe(FAKE_CLI.execPath);
    expect(call.args).toEqual([...FAKE_CLI.execArgv, FAKE_CLI.entry, 'run', '--verbose']);
    expect(call.args.slice(FAKE_CLI.execArgv.length, FAKE_CLI.execArgv.length + 2)).toEqual([FAKE_CLI.entry, 'run']);
    expect(call.options.detached).toBe(true);
    expect((call.options.stdio as unknown[])[0]).toBe('ignore');
    expect(typeof (call.options.stdio as unknown[])[1]).toBe('number');
    expect(children[0]!.unrefCalled).toBe(true);

    expect(job.detached).toBe(true);
    expect(job.pid).toBe(4242);
    expect(job.logPath).not.toBeNull();
    expect(dirname(job.logPath!)).toBe(join(cwd, '.kalfa', 'panel'));
    expect(basename(job.logPath!)).toBe('run-2026-12-04T17-10-53-123Z.log');
    expect(readFileSync(job.logPath!, 'utf8')).toBe('run says hi\n');
    // The panel writes nothing under .kalfa/ but its own logs.
    expect(existsSync(join(cwd, '.kalfa', '.gitignore'))).toBe(false);

    // The stream tails the log, then ends when the run exits.
    const stream = openStream(server, job.id);
    await until('the tailed log', () => textOf(stream.events).includes('run says hi'));
    children[0]!.emit('exit', 0, null);
    await stream.ended;
    expect(stream.events.at(-1)!.event).toBe('exit');
    expect(stream.events.at(-1)!.data.exitCode).toBe(0);
    neverShell(calls);
  });

  it('runs a dry run without confirmation, piped and not detached', async () => {
    const { spawner, calls, children } = fakes();
    const { server } = await start({ spawner });
    const res = await api(server, 'POST', '/api/jobs', { command: 'run', values: { dryRun: true } });
    expect(res.status).toBe(201);
    expect(res.json.job.detached).toBe(false);
    expect(calls[0]!.options.detached).toBeUndefined();
    expect(calls[0]!.args.slice(-2)).toEqual(['run', '--dry-run']);
    children[0]!.end(0);
    neverShell(calls);
  });

  it('confirms autopilot, tails its detached log and excludes other mutating jobs', async () => {
    const children: FakeChild[] = [];
    const { spawner, calls } = recording(({ options }) => {
      const stdio = options.stdio as unknown[];
      expect(stdio[1]).toBe(stdio[2]);
      writeSync(stdio[1] as number, 'autopilot started\n');
      const child = fakeChild(options);
      children.push(child);
      return child as unknown as ChildProcess;
    });
    const { server, cwd } = await start({ spawner, now: Date.UTC(2026, 11, 4, 17, 10, 53, 123) });
    const values = { maxRounds: 2, fixSeverity: 'minor', maxCost: 1.25 };
    const refused = await api(server, 'POST', '/api/jobs', { command: 'auto', values });
    expect(refused.status).toBe(409);
    expect(refused.json.error.code).toBe('confirmation_required');
    expect(calls).toHaveLength(0);

    const started = await api(server, 'POST', '/api/jobs', { command: 'auto', values, confirm: true });
    expect(started.status).toBe(201);
    expect(started.json.job).toMatchObject({
      detached: true,
      logPath: join(cwd, '.kalfa', 'panel', 'auto-2026-12-04T17-10-53-123Z.log'),
    });
    expect(readFileSync(started.json.job.logPath, 'utf8')).toBe('autopilot started\n');
    expect(calls).toHaveLength(1);
    expect(calls[0]!.options.detached).toBe(true);
    expect(calls[0]!.args).toEqual([
      ...FAKE_CLI.execArgv, FAKE_CLI.entry, 'auto', '--max-rounds', '2', '--fix-severity', 'minor', '--max-cost', '1.25',
    ]);
    expect(children[0]!.unrefCalled).toBe(true);
    const busy = await api(server, 'POST', '/api/jobs', { command: 'run', values: { dryRun: true } });
    expect(busy.status).toBe(409);
    expect(busy.json.error.code).toBe('job_active');

    const stream = openStream(server, started.json.job.id);
    await until('the autopilot log', () => textOf(stream.events).includes('autopilot started'));
    children[0]!.emit('exit', 0, null);
    await stream.ended;
    expect(stream.events.at(-1)?.event).toBe('exit');
    expect(stream.events.at(-1)?.data.exitCode).toBe(0);
    neverShell(calls);
  });

  it('refuses stop, --force and --new without confirm: true', async () => {
    const { spawner, calls, children } = fakes();
    const { server } = await start({ spawner });
    const dangerous = [
      { command: 'stop' },
      { command: 'init', values: { force: true } },
      { command: 'followup', values: { force: true } },
      { command: 'spec', values: { goal: 'g', force: true } },
      { command: 'plan', values: { force: true } },
      { command: 'run', values: { dryRun: true, force: true } },
      { command: 'run', values: { dryRun: true, new: true } },
    ];
    for (const body of dangerous) {
      const res = await api(server, 'POST', '/api/jobs', body);
      expect(res.status, JSON.stringify(body)).toBe(409);
      expect(res.json.error.code).toBe('confirmation_required');
      expect((await api(server, 'POST', '/api/jobs', { ...body, confirm: false })).status).toBe(409);
    }
    expect(calls).toHaveLength(0);

    // Confirmed, `stop` is an ordinary job — here a fake; no test runs the real one.
    const stop = await api(server, 'POST', '/api/jobs', { command: 'stop', confirm: true });
    expect(stop.status).toBe(201);
    expect(calls[0]!.args.slice(-1)).toEqual(['stop']);
    children[0]!.end(0);
    neverShell(calls);
  });

  it('refuses a second mutating job while one is active, naming the active job', async () => {
    const { spawner, calls, children } = fakes();
    const { server } = await start({ spawner });
    const first = await api(server, 'POST', '/api/jobs', { command: 'spec', values: { goal: 'g' } });
    expect(first.status).toBe(201);
    const id = first.json.job.id as string;

    for (const body of [
      { command: 'plan' },
      { command: 'init' },
      { command: 'followup' },
      { command: 'run', values: { dryRun: true } },
      { command: 'spec', values: { goal: 'other' } },
    ]) {
      const res = await api(server, 'POST', '/api/jobs', body);
      expect(res.status, JSON.stringify(body)).toBe(409);
      expect(res.json.error.code).toBe('job_active');
      expect(res.json.error.message).toContain(`job ${id}`);
      expect(res.json.error.message).toContain('spec');
    }
    // A read-only command is still fine.
    const contract = await api(server, 'POST', '/api/jobs', { command: 'contract' });
    expect(contract.status).toBe(201);
    children[1]!.end(0);

    children[0]!.end(0);
    await until('the spec job to end', async () =>
      (await api(server, 'GET', `/api/jobs/${id}`)).json.job.status !== 'running',
    );
    const plan = await api(server, 'POST', '/api/jobs', { command: 'plan' });
    expect(plan.status).toBe(201);
    children[2]!.end(0);
    neverShell(calls);
  });

  it('answers bad requests with 400 and unknown jobs with 404', async () => {
    const { spawner, calls } = fakes();
    const { server } = await start({ spawner });
    const bad = [
      { command: 'rm' },
      { command: 'panel' },
      { command: 'validate', values: { plan: '--force' } },
      { command: 'validate', values: { nope: 1 } },
      { command: 'spec', values: { goal: 'g', questions: 'many' } },
      { values: {} },
    ];
    for (const body of bad) expect((await api(server, 'POST', '/api/jobs', body)).status, JSON.stringify(body)).toBe(400);
    expect(calls).toHaveLength(0);
    expect((await api(server, 'GET', '/api/jobs/99')).status).toBe(404);
    expect((await api(server, 'POST', '/api/jobs/99/cancel', {})).status).toBe(404);
    expect((await api(server, 'POST', '/api/jobs/99/input', { text: 'x' })).status).toBe(404);
  });

  it('serves the catalog', async () => {
    const { spawner } = fakes();
    const { server } = await start({ spawner });
    const res = await api(server, 'GET', '/api/commands');
    expect(res.status).toBe(200);
    expect(res.json.commands.map((c: { id: string }) => c.id)).toContain('run');
    expect(res.json.excluded.length).toBeGreaterThan(0);
  });

  it('serves the dangerous autopilot command with the CLI help for its initial plan', async () => {
    const { spawner } = fakes();
    const { server } = await start({ spawner });
    const res = await api(server, 'GET', '/api/commands');
    expect(res.status).toBe(200);
    const auto = (res.json.commands as CatalogCommand[]).find((c) => c.id === 'auto');
    const plan = buildProgram().commands.find((c) => c.name() === 'auto')!.options.find((o) => o.long === '--plan')!;
    expect(auto?.dangerous).toBe(true);
    expect(auto?.options.find((o) => o.flag === '--plan')).toMatchObject({ help: plan.description });
  });
});

describe('job limits', () => {
  it.each(['last output chunk', 'keep-alive'])('disconnects a paused job stream when the %s crosses the backlog limit', async (trigger) => {
    let child!: FakeChild;
    const { spawner } = recording(({ options }) => {
      child = fakeChild(options);
      return child as unknown as ChildProcess;
    });
    const { server } = await start({ spawner });
    const { json } = await api(server, 'POST', '/api/jobs', { command: 'contract' });
    const id = json.job.id as string;
    let response!: ServerResponse;
    let replayPending = 0;
    const write = ServerResponse.prototype.write;
    const writes = vi.spyOn(ServerResponse.prototype, 'write').mockImplementation(function (
      this: ServerResponse,
      ...args: Parameters<ServerResponse['write']>
    ) {
      const result = write.apply(this, args);
      if (args[0] === ': open\n\n') {
        response = this;
        replayPending = this.writableLength;
      }
      return result;
    });
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      const client = await new Promise<IncomingMessage>((resolve, reject) => {
        const req = request({
          host: '127.0.0.1',
          port: server.port,
          path: `/api/jobs/${id}/stream?token=${encodeURIComponent(server.token)}`,
          agent: false,
        }, resolve);
        req.on('error', reject);
        req.end();
      });
      expect(client.statusCode).toBe(200);
      client.pause();
      client.on('error', () => undefined);
      const closed = new Promise<void>((resolve) => client.once('close', resolve));
      const limit = replayPending + MAX_SSE_PENDING_BYTES;
      writes.mockRestore();
      // Cork the real HTTP response so the queued bytes are independent of OS socket buffer sizes.
      response.cork();
      const chunk = 'x'.repeat(64 * 1024);
      // The keep-alive case leaves room for a sample frame and a fill frame both longer than the sample chunk.
      const chunksToFill = Math.floor(limit / chunk.length) - (trigger === 'keep-alive' ? 3 : 2);
      for (let i = 0; i < chunksToFill; i++) child.stdout!.write(chunk);

      if (trigger === 'keep-alive') {
        // Measure the frame overhead at this sequence length and fill exactly to the limit.
        // Node 20 counts each HTTP chunk's hexadecimal length prefix in writableLength, so the
        // sample and the fill must have prefixes of the same width: both between 64 KiB and 1 MiB.
        const before = response.writableLength;
        child.stdout!.write(chunk);
        const overhead = response.writableLength - before - chunk.length;
        const fill = limit - response.writableLength - overhead;
        expect(fill).toBeGreaterThan(chunk.length);
        expect(fill).toBeLessThan(0x100000 - overhead);
        child.stdout!.write('x'.repeat(fill));
        expect(response.writableLength).toBe(limit);
        vi.advanceTimersByTime(15_000);
      } else {
        // Stop producing output on the first write that crosses the limit.
        for (let i = 0; i < 3 && !response.destroyed && response.writableLength <= limit; i++) {
          child.stdout!.write(chunk);
        }
      }

      expect(response.destroyed).toBe(true);
      client.resume();
      await closed;
      expect(client.complete).toBe(false);
      expect((await api(server, 'GET', `/api/jobs/${id}`)).json.job.status).toBe('running');
    } finally {
      writes.mockRestore();
      vi.useRealTimers();
      child.end(0);
    }
  });

  it('caps output at 4 MB, dropping the oldest chunks and saying so', async () => {
    const children: FakeChild[] = [];
    const { spawner } = recording((call) => {
      const c = fakeChild(call.options);
      children.push(c);
      return c as unknown as ChildProcess;
    });
    const { server } = await start({ spawner });
    const { json } = await api(server, 'POST', '/api/jobs', { command: 'contract' });
    const megabyte = 'x'.repeat(1024 * 1024);
    for (let i = 0; i < 6; i++) children[0]!.stdout!.write(`${i}${megabyte}`);
    children[0]!.stdout!.write('the end');
    children[0]!.end(0);
    const job = await until('the job to end', async () => {
      const j = (await api(server, 'GET', `/api/jobs/${json.job.id}`)).json.job as JobView;
      return j.status !== 'running' && j;
    });
    const kept = outputOf(job);
    expect(Buffer.byteLength(kept)).toBeLessThanOrEqual(MAX_OUTPUT_BYTES);
    expect(job.truncated).toBe(true);
    expect(job.droppedBytes).toBeGreaterThanOrEqual(2 * 1024 * 1024);
    expect(kept.startsWith('0')).toBe(false);
    expect(kept.endsWith('the end')).toBe(true);

    const stream = openStream(server, json.job.id);
    await stream.ended;
    expect(stream.events[0]!.event).toBe('truncated');
  });

  it('keeps the last 50 finished jobs', async () => {
    const { spawner } = recording((call) => {
      const c = fakeChild(call.options);
      setImmediate(() => c.end(0));
      return c as unknown as ChildProcess;
    });
    const { server } = await start({ spawner });
    const total = MAX_FINISHED_JOBS + 5;
    for (let i = 0; i < total; i++) {
      const { json } = await api(server, 'POST', '/api/jobs', { command: 'contract' });
      await until('the job to end', async () =>
        (await api(server, 'GET', `/api/jobs/${json.job.id}`)).json.job.status !== 'running',
      );
    }
    const jobs = (await api(server, 'GET', '/api/jobs')).json.jobs as JobView[];
    expect(jobs).toHaveLength(MAX_FINISHED_JOBS);
    expect(jobs[0]!.id).toBe('6');
    expect(jobs.at(-1)!.id).toBe(String(total));
    expect((await api(server, 'GET', '/api/jobs/1')).status).toBe(404);
  });

  it('evicts finished jobs in the order they finished, so the first job started and last to finish is kept', async () => {
    const children: FakeChild[] = [];
    const { spawner } = recording((call) => {
      const c = fakeChild(call.options);
      children.push(c);
      // Every job but the first ends straight away; the first runs until told.
      if (children.length > 1) setImmediate(() => c.end(0));
      return c as unknown as ChildProcess;
    });
    const { server } = await start({ spawner });
    const first = await api(server, 'POST', '/api/jobs', { command: 'contract' });
    expect(first.json.job.id).toBe('1');
    for (let i = 0; i < MAX_FINISHED_JOBS; i++) {
      const { json } = await api(server, 'POST', '/api/jobs', { command: 'contract' });
      await until('the job to end', async () =>
        (await api(server, 'GET', `/api/jobs/${json.job.id}`)).json.job.status !== 'running',
      );
    }
    children[0]!.end(0);
    const res = await until('job 1 to finish or be forgotten', async () => {
      const r = await api(server, 'GET', '/api/jobs/1');
      return (r.status !== 200 || r.json.job.status !== 'running') && r;
    });
    expect(res.status).toBe(200);
    expect(res.json.job.status).toBe('exited');

    const jobs = (await api(server, 'GET', '/api/jobs')).json.jobs as JobView[];
    expect(jobs).toHaveLength(MAX_FINISHED_JOBS);
    // Still listed oldest-started first; job 2, the first to finish, is the one forgotten.
    expect(jobs[0]!.id).toBe('1');
    expect(jobs[1]!.id).toBe('3');
    expect((await api(server, 'GET', '/api/jobs/2')).status).toBe(404);
    const stream = openStream(server, '1');
    await stream.ended;
    expect(stream.events.at(-1)!.event).toBe('exit');
  });

  it('disconnects a stream client that stops reading, instead of queueing live output for it without bound', async () => {
    const children: FakeChild[] = [];
    const { spawner } = recording((call) => {
      const c = fakeChild(call.options);
      children.push(c);
      return c as unknown as ChildProcess;
    });
    const { server } = await start({ spawner });
    const { json } = await api(server, 'POST', '/api/jobs', { command: 'contract' });

    const res = await new Promise<IncomingMessage>((resolve, reject) => {
      const req = request(
        {
          host: '127.0.0.1',
          port: server.port,
          path: `/api/jobs/${json.job.id}/stream?token=${encodeURIComponent(server.token)}`,
          headers: { host: `127.0.0.1:${server.port}` },
          agent: false,
        },
        resolve,
      );
      req.on('error', reject);
      req.end();
    });
    expect(res.statusCode).toBe(200);
    // A client that has stopped reading: nothing it is sent leaves the socket buffers.
    res.pause();

    const megabyte = 'x'.repeat(1024 * 1024);
    const total = 4 * MAX_SSE_PENDING_BYTES;
    for (let sent = 0; sent < total; sent += megabyte.length) {
      children[0]!.stdout!.write(megabyte);
      await new Promise((r) => setImmediate(r));
    }

    let received = 0;
    const gone = new Promise<void>((resolve) => {
      res.on('end', () => resolve());
      res.on('close', () => resolve());
      res.on('error', () => resolve());
      res.socket.on('close', () => resolve());
    });
    res.on('data', (data: Buffer) => (received += data.length));
    res.resume();
    let timer: NodeJS.Timeout | undefined;
    const timedOut = await Promise.race([
      gone.then(() => false),
      new Promise<boolean>((r) => (timer = setTimeout(() => r(true), 10_000))),
    ]);
    clearTimeout(timer);
    res.destroy();
    // The server dropped the client while the job still ran; it can reconnect and replay.
    expect(timedOut).toBe(false);
    expect(received).toBeLessThan(total);
    const job = (await api(server, 'GET', `/api/jobs/${json.job.id}`)).json.job as JobView;
    expect(job.status).toBe('running');
    children[0]!.end(0);
  }, 30_000);
});

describe('panel shutdown', () => {
  it('refuses a job whose request finishes while shutdown waits for a piped child, and spawns nothing', async () => {
    const { spawner, calls } = recording((call) => fakeChild(call.options) as unknown as ChildProcess);
    const { server } = await start({ spawner });
    const first = await api(server, 'POST', '/api/jobs', { command: 'contract' });
    expect(first.status).toBe(201);

    const body = JSON.stringify({ command: 'contract' });
    let send!: (rest: string) => void;
    const answer = new Promise<{ status: number; json: any }>((resolve, reject) => {
      const req = request(
        {
          host: '127.0.0.1',
          port: server.port,
          method: 'POST',
          path: '/api/jobs',
          headers: {
            host: `127.0.0.1:${server.port}`,
            'x-kalfa-token': server.token,
            'content-type': 'application/json',
            'content-length': Buffer.byteLength(body),
          },
          agent: false,
        },
        (res) => {
          let text = '';
          res.setEncoding('utf8');
          res.on('data', (t: string) => (text += t));
          res.on('end', () => resolve({ status: res.statusCode ?? 0, json: text ? JSON.parse(text) : undefined }));
          res.on('error', reject);
        },
      );
      req.on('error', reject);
      req.write(body.slice(0, 5));
      send = (rest) => req.end(rest);
    });
    // Let the server read the headers and start waiting for the body.
    await new Promise((r) => setTimeout(r, 100));

    // The fake child never exits, so shutdown waits for it with the server still answering.
    const closing = server.close();
    send(body.slice(5));
    const late = await answer;
    expect(late.status).toBe(503);
    expect(late.json.error.code).toBe('shutting_down');
    expect(calls).toHaveLength(1);
    await closing;
  }, 30_000);
});
