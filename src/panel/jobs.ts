import type { ChildProcess, SpawnOptions } from 'node:child_process';
import { closeSync, fstatSync, mkdirSync, openSync, readSync } from 'node:fs';
import { join } from 'node:path';
import { StringDecoder } from 'node:string_decoder';
import { killTree, STDIO_DRAIN_MS } from '../process/kill-tree.js';
import { ArgvError, CATALOG, EXCLUDED, buildArgv, findCommand, isDangerous } from './commands.js';
import { HttpError, json, sse, type PanelContext, type Route } from './route.js';
import type { SseStream } from './sse.js';

/**
 * The command and job API (docs/PANEL.md, P3; docs/adr/0027, 0028, 0029).
 *
 * A job is one spawned CLI invocation: the same CLI that runs the panel
 * (`execPath`, `execArgv`, entry), with the argv `buildArgv` made from the
 * catalog. Never through a shell. Jobs live in memory only.
 */

/** Output kept per job; older chunks are dropped past it, and the job says so. */
export const MAX_OUTPUT_BYTES = 4 * 1024 * 1024;
/** Finished jobs kept in memory; the oldest beyond this are forgotten. */
export const MAX_FINISHED_JOBS = 50;
/** How often a detached run's log file is checked for new output. */
export const TAIL_POLL_MS = 200;
/** Largest single read from a run's log file. */
const TAIL_READ_BYTES = 64 * 1024;
const KEEP_ALIVE_MS = 15_000;
/**
 * Live output a stream client may leave unread before it is disconnected
 * (docs/adr/0040). It can reconnect and replay what the job still keeps.
 */
export const MAX_SSE_PENDING_BYTES = 2 * MAX_OUTPUT_BYTES;

/** `stdin` chunks are the lines the panel sent to the job, kept so a replay reads as a conversation. */
export type ChunkStream = 'stdout' | 'stderr' | 'stdin';

export interface OutputChunk {
  readonly seq: number;
  readonly stream: ChunkStream;
  readonly text: string;
}

export type JobStatus = 'running' | 'exited' | 'cancelled' | 'failed';

export interface JobView {
  id: string;
  command: string;
  /** The argv after the CLI entry, for display: `kalfa <argv...>`. */
  argv: string[];
  status: JobStatus;
  startedAt: string;
  endedAt: string | null;
  exitCode: number | null;
  signal: string | null;
  cancelled: boolean;
  /** Why the process could not be started or failed outside its own exit code. */
  error: string | null;
  pid: number | null;
  /** A detached `run`: its output goes to this file, which the stream tails. */
  logPath: string | null;
  detached: boolean;
  /** `POST /api/jobs/:id/input` reaches it (while it runs). */
  acceptsInput: boolean;
  /** Output was over the cap and the oldest chunks were dropped. */
  truncated: boolean;
  droppedChunks: number;
  droppedBytes: number;
  output?: OutputChunk[];
}

type JobEvent = { type: 'output'; chunk: OutputChunk } | { type: 'exit' };

interface Job {
  readonly id: string;
  readonly command: string;
  readonly argv: string[];
  readonly mutating: boolean;
  readonly detached: boolean;
  readonly acceptsInput: boolean;
  readonly startedAt: number;
  endedAt: number | null;
  /** Order the job finished in, for evicting the longest-finished first. */
  finishedSeq: number;
  exitCode: number | null;
  signal: string | null;
  cancelled: boolean;
  error: string | null;
  pid: number | null;
  logPath: string | null;
  chunks: OutputChunk[];
  bytes: number;
  nextSeq: number;
  droppedChunks: number;
  droppedBytes: number;
  child: ChildProcess | null;
  readonly listeners: Set<(e: JobEvent) => void>;
  /** Stops the log tail of a detached run. */
  stopTail: (() => void) | null;
  readonly done: Promise<void>;
  finish: () => void;
}

const iso = (ms: number): string => new Date(ms).toISOString();
const isRunning = (job: Job): boolean => job.endedAt === null;

function statusOf(job: Job): JobStatus {
  if (isRunning(job)) return 'running';
  if (job.cancelled) return 'cancelled';
  if (job.error !== null && job.exitCode === null && job.signal === null) return 'failed';
  return 'exited';
}

function view(job: Job, withOutput: boolean): JobView {
  return {
    id: job.id,
    command: job.command,
    argv: [...job.argv],
    status: statusOf(job),
    startedAt: iso(job.startedAt),
    endedAt: job.endedAt === null ? null : iso(job.endedAt),
    exitCode: job.exitCode,
    signal: job.signal,
    cancelled: job.cancelled,
    error: job.error,
    pid: job.pid,
    logPath: job.logPath,
    detached: job.detached,
    acceptsInput: job.acceptsInput,
    truncated: job.droppedChunks > 0,
    droppedChunks: job.droppedChunks,
    droppedBytes: job.droppedBytes,
    ...(withOutput ? { output: [...job.chunks] } : {}),
  };
}

const isPlainObject = (v: unknown): v is Record<string, unknown> =>
  typeof v === 'object' && v !== null && !Array.isArray(v);

export class JobManager {
  private readonly jobs = new Map<string, Job>();
  private counter = 0;
  private finishedCounter = 0;
  /** Set once shutdown starts; no job starts after it (docs/adr/0041). */
  private closing = false;

  constructor(private readonly ctx: PanelContext) {}

  list(): JobView[] {
    return [...this.jobs.values()].map((j) => view(j, false));
  }

  get(id: string): JobView | undefined {
    const job = this.jobs.get(id);
    return job ? view(job, true) : undefined;
  }

  /** Validate and start a job. Throws `HttpError` for every refusal. */
  start(body: unknown): JobView {
    if (this.closing) throw new HttpError(503, 'shutting_down', 'the panel is shutting down — no new jobs start');
    if (!isPlainObject(body)) throw new HttpError(400, 'bad_request', 'body must be a JSON object');
    const { command, values, confirm } = body;
    if (typeof command !== 'string') throw new HttpError(400, 'bad_request', 'command must be a string');
    if (confirm !== undefined && typeof confirm !== 'boolean') {
      throw new HttpError(400, 'bad_request', 'confirm must be true or false');
    }

    let argv: string[];
    try {
      argv = buildArgv(command, values);
    } catch (err) {
      if (err instanceof ArgvError) throw new HttpError(400, err.code, err.message);
      throw err;
    }
    const entry = findCommand(command)!;
    const opts = isPlainObject(values) ? values : {};

    if (isDangerous(command, opts) && confirm !== true) {
      throw new HttpError(
        409,
        'confirmation_required',
        `kalfa ${argv.join(' ')} needs confirmation — send it again with confirm: true`,
      );
    }
    if (entry.mutating) {
      const active = [...this.jobs.values()].find((j) => j.mutating && isRunning(j));
      if (active) {
        throw new HttpError(
          409,
          'job_active',
          `job ${active.id} (kalfa ${active.argv.join(' ')}) is still running — wait for it or cancel it first`,
        );
      }
    }

    const detached = command === 'run' && opts['dryRun'] !== true;
    const acceptsInput = Boolean(entry.acceptsInput) && opts['noInterview'] !== true;
    const job = this.create(command, argv, entry.mutating, detached, acceptsInput);
    try {
      if (detached) this.spawnDetached(job);
      else this.spawnPiped(job);
    } catch (err) {
      job.error = (err as Error).message ?? String(err);
      job.finish();
    }
    return view(job, false);
  }

  /** Send one line to the job's stdin. */
  input(id: string, body: unknown): void {
    const job = this.require(id);
    if (!isPlainObject(body) || typeof body['text'] !== 'string') {
      throw new HttpError(400, 'bad_request', 'body must be { "text": "<one line>" }');
    }
    const text = body['text'];
    if (/[\r\n]/.test(text)) throw new HttpError(400, 'bad_request', 'text must be one line, without line breaks');
    if (!isRunning(job)) throw new HttpError(409, 'not_running', `job ${job.id} has finished`);
    const stdin = job.child?.stdin;
    if (!job.acceptsInput || !stdin || !stdin.writable) {
      throw new HttpError(409, 'no_input', `job ${job.id} does not read input`);
    }
    stdin.write(`${text}\n`);
    this.append(job, 'stdin', `${text}\n`);
  }

  /** End the job's process tree. */
  cancel(id: string): JobView {
    const job = this.require(id);
    if (!isRunning(job)) throw new HttpError(409, 'not_running', `job ${job.id} has finished`);
    job.cancelled = true;
    if (job.child) killTree(job.child, { descendants: true, fallback: true });
    return view(job, false);
  }

  /** SSE: replay the output so far, then follow, then an `exit` event. */
  stream(id: string, stream: SseStream): void {
    const job = this.require(id);
    stream.keepAlive(KEEP_ALIVE_MS);
    // Snapshot and subscribe in one synchronous step, so no chunk falls between.
    if (job.droppedChunks > 0) {
      stream.send('truncated', { droppedChunks: job.droppedChunks, droppedBytes: job.droppedBytes });
    }
    for (const chunk of job.chunks) stream.send('output', chunk, chunk.seq);
    if (!isRunning(job)) {
      stream.send('exit', view(job, false));
      stream.close();
      return;
    }
    // The replay is bounded by the job's own history; only live output counts.
    const limit = stream.pendingBytes + MAX_SSE_PENDING_BYTES;
    const listener = (e: JobEvent): void => {
      if (e.type === 'output') {
        // A client this far behind would hold output the job has long dropped.
        if (stream.pendingBytes > limit) {
          stream.abort();
          return;
        }
        stream.send('output', e.chunk, e.chunk.seq);
      } else {
        stream.send('exit', view(job, false));
        stream.close();
      }
    };
    job.listeners.add(listener);
    stream.onClose(() => job.listeners.delete(listener));
  }

  /**
   * The panel is closing: end every piped job and stop tailing logs. A
   * detached `run` keeps running — it must outlive the panel.
   */
  async shutdown(): Promise<void> {
    // First, so a request that arrives while the sweep waits starts nothing.
    this.closing = true;
    const waits: Array<Promise<void>> = [];
    for (const job of this.jobs.values()) {
      if (!isRunning(job)) continue;
      if (job.detached) {
        job.stopTail?.();
        job.listeners.clear();
        continue;
      }
      job.cancelled = true;
      if (job.child) killTree(job.child, { descendants: true, fallback: true });
      waits.push(
        Promise.race([
          job.done,
          new Promise<void>((resolve) => setTimeout(resolve, STDIO_DRAIN_MS * 2).unref()),
        ]),
      );
    }
    await Promise.all(waits);
  }

  private require(id: string): Job {
    const job = this.jobs.get(id);
    if (!job) throw new HttpError(404, 'not_found', `no such job: ${id}`);
    return job;
  }

  private create(command: string, argv: string[], mutating: boolean, detached: boolean, acceptsInput: boolean): Job {
    this.counter += 1;
    let resolveDone!: () => void;
    const done = new Promise<void>((resolve) => (resolveDone = resolve));
    const job: Job = {
      id: String(this.counter),
      command,
      argv,
      mutating,
      detached,
      acceptsInput,
      startedAt: this.ctx.clock.now(),
      endedAt: null,
      finishedSeq: 0,
      exitCode: null,
      signal: null,
      cancelled: false,
      error: null,
      pid: null,
      logPath: null,
      chunks: [],
      bytes: 0,
      nextSeq: 0,
      droppedChunks: 0,
      droppedBytes: 0,
      child: null,
      listeners: new Set(),
      stopTail: null,
      done,
      finish: () => {
        if (!isRunning(job)) return;
        job.stopTail?.();
        job.endedAt = this.ctx.clock.now();
        job.finishedSeq = ++this.finishedCounter;
        job.child?.stdout?.destroy();
        job.child?.stderr?.destroy();
        job.child?.stdin?.destroy();
        job.child = null;
        for (const listener of [...job.listeners]) listener({ type: 'exit' });
        job.listeners.clear();
        this.prune();
        resolveDone();
      },
    };
    this.jobs.set(job.id, job);
    return job;
  }

  private args(job: Job): string[] {
    return [...this.ctx.cli.execArgv, this.ctx.cli.entry, ...job.argv];
  }

  private spawnPiped(job: Job): void {
    const options: SpawnOptions = {
      cwd: this.ctx.cwd,
      shell: false,
      windowsHide: true,
      stdio: [job.acceptsInput ? 'pipe' : 'ignore', 'pipe', 'pipe'],
    };
    const child = this.ctx.spawner(this.ctx.cli.execPath, this.args(job), options);
    job.child = child;
    job.pid = child.pid ?? null;

    for (const name of ['stdout', 'stderr'] as const) {
      const pipe = child[name];
      if (!pipe) continue;
      const decoder = new StringDecoder('utf8');
      pipe.on('data', (data: Buffer) => this.append(job, name, decoder.write(data)));
      pipe.on('end', () => this.append(job, name, decoder.end()));
      pipe.on('error', () => undefined);
    }
    // A child that exits before reading stdin must not crash the panel with EPIPE.
    child.stdin?.on('error', () => undefined);

    child.on('error', (err) => {
      job.error = err.message;
      // No pid: it never started, and no `exit` or `close` is coming.
      if (child.pid === undefined) job.finish();
    });
    child.on('exit', (code, signal) => {
      job.exitCode = code;
      job.signal = signal;
      // A grandchild holding the pipes open must not keep the job running forever.
      setTimeout(() => job.finish(), STDIO_DRAIN_MS).unref();
    });
    child.on('close', (code, signal) => {
      job.exitCode = code;
      job.signal = signal;
      job.finish();
    });
  }

  /**
   * A real `run` must outlive the panel: detached, output appended to
   * `.kalfa/panel/run-<timestamp>.log`, unref'd, and tailed from that file.
   */
  private spawnDetached(job: Job): void {
    // Only the log directory: `run`'s own preflight claims `.kalfa/` (its
    // `.gitignore`) before it checks for uncommitted work.
    const dir = join(this.ctx.cwd, this.ctx.stateDir, 'panel');
    mkdirSync(dir, { recursive: true });
    const stamp = iso(this.ctx.clock.now()).replace(/[:.]/g, '-');
    const logPath = join(dir, `run-${stamp}.log`);
    job.logPath = logPath;

    const fd = openSync(logPath, 'a');
    let offset: number;
    let child: ChildProcess;
    try {
      offset = fstatSync(fd).size;
      child = this.ctx.spawner(this.ctx.cli.execPath, this.args(job), {
        cwd: this.ctx.cwd,
        shell: false,
        windowsHide: true,
        detached: true,
        stdio: ['ignore', fd, fd],
      });
    } finally {
      // The child holds its own copy; keeping ours would lock the file on Windows.
      closeSync(fd);
    }
    child.unref();
    job.child = child;
    job.pid = child.pid ?? null;

    const decoder = new StringDecoder('utf8');
    const readNew = (): void => {
      let rfd: number;
      try {
        rfd = openSync(logPath, 'r');
      } catch {
        return;
      }
      try {
        const buffer = Buffer.alloc(TAIL_READ_BYTES);
        for (;;) {
          const n = readSync(rfd, buffer, 0, buffer.length, offset);
          if (n <= 0) break;
          offset += n;
          this.append(job, 'stdout', decoder.write(buffer.subarray(0, n)));
        }
      } catch {
        // Unreadable for a moment; the next poll tries again.
      } finally {
        closeSync(rfd);
      }
    };
    const timer = setInterval(readNew, TAIL_POLL_MS);
    timer.unref();
    let tailing = true;
    job.stopTail = () => {
      if (!tailing) return;
      tailing = false;
      clearInterval(timer);
    };

    const end = (): void => {
      if (tailing) {
        readNew();
        this.append(job, 'stdout', decoder.end());
      }
      job.finish();
    };
    child.on('error', (err) => {
      job.error = err.message;
      if (child.pid === undefined) end();
    });
    child.on('exit', (code, signal) => {
      job.exitCode = code;
      job.signal = signal;
      end();
    });
  }

  private append(job: Job, stream: ChunkStream, text: string): void {
    if (text === '') return;
    const chunk: OutputChunk = { seq: job.nextSeq++, stream, text };
    job.chunks.push(chunk);
    job.bytes += Buffer.byteLength(text);
    while (job.bytes > MAX_OUTPUT_BYTES && job.chunks.length > 1) {
      const dropped = job.chunks.shift()!;
      const size = Buffer.byteLength(dropped.text);
      job.bytes -= size;
      job.droppedChunks += 1;
      job.droppedBytes += size;
    }
    for (const listener of [...job.listeners]) listener({ type: 'output', chunk });
  }

  /** Forget the jobs that finished longest ago; the listing stays in start order. */
  private prune(): void {
    const finished = [...this.jobs.values()].filter((j) => !isRunning(j)).sort((a, b) => a.finishedSeq - b.finishedSeq);
    for (const job of finished.slice(0, Math.max(0, finished.length - MAX_FINISHED_JOBS))) {
      this.jobs.delete(job.id);
    }
  }
}

/**
 * The command and job API: start an allow-listed CLI command, follow its
 * output, feed its interview, cancel it.
 */
export function routes(ctx: PanelContext): Route[] {
  const jobs = new JobManager(ctx);
  ctx.onClose(() => jobs.shutdown());

  return [
    {
      method: 'GET',
      path: '/api/commands',
      handle: () => json({ commands: CATALOG, excluded: EXCLUDED }),
    },
    {
      method: 'GET',
      path: '/api/jobs',
      handle: () => json({ jobs: jobs.list() }),
    },
    {
      method: 'POST',
      path: '/api/jobs',
      handle: (req) => json({ job: jobs.start(req.body) }, 201),
    },
    {
      method: 'GET',
      path: '/api/jobs/:id',
      handle: (req) => {
        const job = jobs.get(req.params['id'] ?? '');
        if (!job) throw new HttpError(404, 'not_found', `no such job: ${req.params['id'] ?? ''}`);
        return json({ job });
      },
    },
    {
      method: 'GET',
      path: '/api/jobs/:id/stream',
      stream: true,
      handle: (req) => {
        const id = req.params['id'] ?? '';
        if (!jobs.get(id)) throw new HttpError(404, 'not_found', `no such job: ${id}`);
        return sse((stream) => jobs.stream(id, stream));
      },
    },
    {
      method: 'POST',
      path: '/api/jobs/:id/input',
      handle: (req) => {
        jobs.input(req.params['id'] ?? '', req.body);
        return json({ ok: true });
      },
    },
    {
      method: 'POST',
      path: '/api/jobs/:id/cancel',
      handle: (req) => json({ job: jobs.cancel(req.params['id'] ?? '') }),
    },
  ];
}
