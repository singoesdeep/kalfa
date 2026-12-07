import { spawnSync } from 'node:child_process';
import { unlinkSync } from 'node:fs';
import { join } from 'node:path';
import { AUTO_STOP_POLL_MS, AUTO_STOP_WAIT_ATTEMPTS, readAutoStopAck, requestAutoStop } from '../auto/stop.js';
import { Journal } from '../journal/journal.js';
import { isProcessAlive, readLock } from '../state/lock.js';
import { readRunRecord } from '../state/store.js';

/**
 * `kalfa stop`.
 *
 * The interrupted tohum run was stopped by killing more than 30 processes by
 * hand, and the lock went on naming the dead pid. `stop` ends the process
 * that holds the lock and everything under it, journals that it did, and
 * leaves the run resumable: it never sets `finishedAt`.
 *
 * The lock's pid is trusted exactly as `acquireLock` and status liveness
 * trust it (ADR 0005). Killing sits behind `TreeKill` so tests never touch a
 * real process; what the real killer does is built by pure functions below so
 * it can be checked without executing anything.
 */

/** One step of a tree kill, as data. */
export type KillStep =
  | { kind: 'exec'; command: string; args: string[] }
  | { kind: 'signal'; pids: number[]; signal: 'SIGTERM' | 'SIGKILL' }
  | { kind: 'wait'; ms: number };

/** Default time a POSIX tree gets between SIGTERM and SIGKILL. */
export const DEFAULT_GRACE_MS = 5000;

/** Windows: one `taskkill` takes the whole tree, forcibly. */
export function windowsKillPlan(pid: number): KillStep[] {
  return [{ kind: 'exec', command: 'taskkill', args: ['/PID', String(pid), '/T', '/F'] }];
}

/**
 * POSIX: SIGTERM to the root and each descendant, a grace period, then
 * SIGKILL to the same set. Descendants are signalled deepest first so a parent
 * cannot respawn a child it has not yet been told to stop for.
 */
export function posixKillPlan(pid: number, descendants: number[], graceMs = DEFAULT_GRACE_MS): KillStep[] {
  const pids = [...[...descendants].reverse().filter((p) => p !== pid), pid];
  return [
    { kind: 'signal', pids, signal: 'SIGTERM' },
    { kind: 'wait', ms: graceMs },
    { kind: 'signal', pids, signal: 'SIGKILL' },
  ];
}

/** Parse `ps -A -o pid=,ppid=` output into [pid, ppid] pairs. */
export function parseProcessTable(text: string): Array<[number, number]> {
  const rows: Array<[number, number]> = [];
  for (const line of text.split('\n')) {
    const [a, b] = line.trim().split(/\s+/);
    const pid = Number(a);
    const ppid = Number(b);
    if (Number.isInteger(pid) && Number.isInteger(ppid) && pid > 0) rows.push([pid, ppid]);
  }
  return rows;
}

/** Every descendant of `root` in a process table, breadth first. */
export function descendantsOf(root: number, table: Array<[number, number]>): number[] {
  const children = new Map<number, number[]>();
  for (const [pid, ppid] of table) {
    if (pid === ppid) continue;
    const list = children.get(ppid) ?? [];
    list.push(pid);
    children.set(ppid, list);
  }
  const seen = new Set<number>([root]);
  const out: number[] = [];
  const queue = [root];
  while (queue.length > 0) {
    const next = queue.shift() as number;
    for (const child of children.get(next) ?? []) {
      if (seen.has(child)) continue;
      seen.add(child);
      out.push(child);
      queue.push(child);
    }
  }
  return out;
}

/** The plan for this platform. `descendants` is ignored on Windows. */
export function treeKillPlan(
  pid: number,
  platform: NodeJS.Platform,
  descendants: number[] = [],
  graceMs = DEFAULT_GRACE_MS,
): KillStep[] {
  return platform === 'win32' ? windowsKillPlan(pid) : posixKillPlan(pid, descendants, graceMs);
}

/**
 * Ends a process and all of its descendants. Rejects when any part of the
 * tree could not be signalled or listed, after attempting the rest of it.
 */
export interface TreeKill {
  kill(pid: number): Promise<void>;
}

/** What running a command reported: its exit status, or why it never ran. */
export interface ExecResult {
  status: number | null;
  error?: string;
  stderr?: string;
}

/** Outcome of one signal: delivered, or the process was already gone. */
export type SignalOutcome = 'sent' | 'gone';

/** The side effects a kill plan needs; injected so the executor is testable. */
export interface KillEffects {
  exec(command: string, args: string[]): ExecResult;
  /**
   * Returns 'gone' for a process that no longer exists (ESRCH). Throws for
   * anything else (EPERM, ...): that is a real failure to signal it.
   */
  signal(pid: number, signal: 'SIGTERM' | 'SIGKILL'): SignalOutcome;
  sleep(ms: number): Promise<void>;
}

/** A tree kill that ran every step it could but did not fully succeed. */
export class TreeKillError extends Error {
  constructor(readonly failures: string[]) {
    super(`tree kill incomplete: ${failures.join('; ')}`);
    this.name = 'TreeKillError';
  }
}

/**
 * Runs every step, continuing past individual failures so one unsignallable
 * process does not spare the rest of the tree. Returns what failed.
 */
export async function executeKillPlan(steps: KillStep[], effects: KillEffects): Promise<string[]> {
  const failures: string[] = [];
  for (const step of steps) {
    if (step.kind === 'wait') {
      await effects.sleep(step.ms);
    } else if (step.kind === 'exec') {
      const line = [step.command, ...step.args].join(' ');
      let result: ExecResult;
      try {
        result = effects.exec(step.command, step.args);
      } catch (err) {
        result = { status: null, error: errorText(err) };
      }
      if (result.error !== undefined) {
        failures.push(`${line} could not run: ${result.error}`);
      } else if (result.status !== 0) {
        const detail = result.stderr?.trim();
        failures.push(`${line} exited with status ${String(result.status)}${detail ? `: ${detail}` : ''}`);
      }
    } else {
      for (const pid of step.pids) {
        try {
          effects.signal(pid, step.signal);
        } catch (err) {
          failures.push(`${step.signal} to pid ${pid} failed: ${errorText(err)}`);
        }
      }
    }
  }
  return failures;
}

function errorText(err: unknown): string {
  if (err instanceof Error) {
    const code = (err as NodeJS.ErrnoException).code;
    return code && !err.message.includes(code) ? `${code} ${err.message}` : err.message;
  }
  return String(err);
}

const realEffects: KillEffects = {
  exec(command, args) {
    const r = spawnSync(command, args, {
      stdio: ['ignore', 'ignore', 'pipe'],
      encoding: 'utf8',
      windowsHide: true,
    });
    if (r.error) return { status: r.status, error: errorText(r.error) };
    return { status: r.status, stderr: r.stderr };
  },
  signal(pid, signal) {
    try {
      process.kill(pid, signal);
      return 'sent';
    } catch (err) {
      // Exited between listing and signalling: nothing left to stop.
      if ((err as NodeJS.ErrnoException).code === 'ESRCH') return 'gone';
      throw err;
    }
  },
  sleep: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
};

/** `ps -A -o pid=,ppid=` output. Throws when ps cannot run or fails. */
export function listProcesses(): string {
  const ps = spawnSync('ps', ['-A', '-o', 'pid=,ppid='], { encoding: 'utf8' });
  if (ps.error) throw ps.error;
  if (ps.status !== 0) {
    const detail = ps.stderr?.trim();
    throw new Error(`ps exited with status ${String(ps.status)}${detail ? `: ${detail}` : ''}`);
  }
  return ps.stdout;
}

/**
 * The real tree kill. Tests inject `effects` and `list` so they can check
 * what it would do without touching a process. A failed process listing is
 * reported, not hidden: the root is still signalled, then the kill rejects.
 */
export function systemTreeKill(
  platform: NodeJS.Platform = process.platform,
  graceMs = DEFAULT_GRACE_MS,
  inject: { effects?: KillEffects; list?: () => string } = {},
): TreeKill {
  const effects = inject.effects ?? realEffects;
  const list = inject.list ?? listProcesses;
  return {
    async kill(pid) {
      const failures: string[] = [];
      let descendants: number[] = [];
      if (platform !== 'win32') {
        try {
          descendants = descendantsOf(pid, parseProcessTable(list()));
        } catch (err) {
          failures.push(`could not list descendants of pid ${pid}, so only it was signalled: ${errorText(err)}`);
        }
      }
      failures.push(...(await executeKillPlan(treeKillPlan(pid, platform, descendants, graceMs), effects)));
      if (failures.length > 0) throw new TreeKillError(failures);
    },
  };
}

export interface StopOptions {
  cwd: string;
  stateDir?: string;
  write: (text: string) => void;
  treeKill: TreeKill;
  /** Injection seam for tests; the real pid check otherwise. */
  isAlive?: (pid: number) => boolean;
  now?: () => Date;
  sleep?: (ms: number) => Promise<void>;
  /** How many times to re-check that the pid died after the kill. */
  confirmAttempts?: number;
  confirmIntervalMs?: number;
}

/**
 * Returns the process exit code: 0 when nothing was running, or when the
 * runner is confirmed dead and the tree kill reported no failure.
 */
export async function stopRun(opts: StopOptions): Promise<number> {
  const { cwd, write } = opts;
  const stateDir = opts.stateDir ?? '.kalfa';
  const isAlive = opts.isAlive ?? isProcessAlive;
  const now = opts.now ?? (() => new Date());
  const sleep = opts.sleep ?? realEffects.sleep;

  const lock = readLock(cwd, stateDir);
  if (!lock) {
    write('nothing is running: no run lock in this repository\n');
    return 0;
  }
  const resume = lock.command === 'kalfa auto' ? 'kalfa auto --resume' : `kalfa run --run-id ${lock.runId}`;
  if (!isAlive(lock.pid)) {
    if (lock.command === 'kalfa auto') {
      // A dead autopilot owner's lock says nothing about its chain: it may
      // have saved a terminal result before dying. Only its acknowledgement
      // proves a resumable interruption was saved (ADR 0085, 0096).
      if (readAutoStopAck(cwd, stateDir, lock)) {
        write(
          `nothing is running: autopilot (pid ${lock.pid}) recorded an interruption but left its lock behind\n` +
            `resume with: ${resume}\n`,
        );
        return 0;
      }
      write(
        `stale lock: autopilot run ${lock.runId}'s lock names pid ${lock.pid}, which is not alive, ` +
          'and it recorded no interruption: the chain may have ended, or its checkpoint may not have been saved\n' +
          'see: kalfa status\n',
      );
      return 1;
    }
    write(
      `nothing is running: run ${lock.runId}'s lock names pid ${lock.pid}, which is not alive\n` +
        `resume with: ${resume}\n`,
    );
    return 0;
  }

  if (lock.command === 'kalfa auto') {
    requestAutoStop(cwd, stateDir, lock, now());
    // The owner writes the interruption report before releasing the lock.
    // Its run id can change while the stop request is being delivered.
    for (let attempt = 0; attempt < AUTO_STOP_WAIT_ATTEMPTS; attempt += 1) {
      await sleep(AUTO_STOP_POLL_MS);
      const current = readLock(cwd, stateDir);
      if (current?.pid !== lock.pid || current.startedAt !== lock.startedAt) {
        // A released lock alone is not a stop: the chain may have ended on its
        // own, or failed to save its checkpoint, and then cannot be resumed.
        // The acknowledgement is shared by every stop waiting on this owner.
        if (readAutoStopAck(cwd, stateDir, lock)) {
          write(`stopped autopilot (pid ${lock.pid})\nresume with: ${resume}\n`);
          return 0;
        }
        write(
          `autopilot (pid ${lock.pid}) released its lock without recording an interruption: ` +
            'the chain may have ended, or its checkpoint could not be saved\n' +
            'see: kalfa status\n',
        );
        return 1;
      }
      if (!isAlive(lock.pid)) {
        write(`autopilot exited before releasing its lock\nresume with: ${resume}\n`);
        return 1;
      }
    }
    write(`autopilot stop requested for pid ${lock.pid}; still waiting for its checkpoint\n`);
    return 1;
  }

  let killError: string | undefined;
  try {
    await opts.treeKill.kill(lock.pid);
  } catch (err) {
    killError = err instanceof Error ? err.message : String(err);
  }

  const attempts = Math.max(1, opts.confirmAttempts ?? 10);
  let dead = !isAlive(lock.pid);
  for (let i = 1; i < attempts && !dead; i += 1) {
    await sleep(opts.confirmIntervalMs ?? 200);
    dead = !isAlive(lock.pid);
  }

  // Same best-effort ownership check as acquireLock's release: only drop the
  // lock if it still names what we read, so a run that took over keeps it.
  let lockRemoved = false;
  let lockNote: string;
  if (!dead) {
    lockNote = `pid ${lock.pid} is still alive — the lock was left in place`;
  } else {
    const current = readLock(cwd, stateDir);
    if (!current) {
      lockNote = 'the lock was already released';
    } else if (current.pid === lock.pid && current.runId === lock.runId) {
      try {
        unlinkSync(join(cwd, stateDir, 'run.lock'));
        lockRemoved = true;
        lockNote = 'lock removed';
      } catch (err) {
        lockNote = `the lock could not be removed (${(err as Error).message}) — it was left in place`;
      }
    } else {
      lockNote = 'the lock changed after the stop began — it was left in place';
    }
  }

  const interrupted = interruptedTasks(cwd, stateDir, lock.runId);

  new Journal(cwd, lock.runId, stateDir).event('run_stopped', {
    at: now().toISOString(),
    pid: lock.pid,
    confirmedDead: dead,
    lockRemoved,
    interrupted: interrupted ?? [],
    ...(killError ? { killError } : {}),
  });

  write(
    dead
      ? `stopped run ${lock.runId} (pid ${lock.pid})\n`
      : `could not stop run ${lock.runId}: pid ${lock.pid} is still alive after the kill\n`,
  );
  if (killError) {
    write(`the tree kill did not fully succeed, so some processes may still be running: ${killError}\n`);
  }
  write(`${lockNote}\n`);
  if (interrupted === undefined) {
    write('interrupted tasks: unknown (no readable run state for this run)\n');
  } else {
    write(
      `${interrupted.length} task(s) interrupted` +
        (interrupted.length > 0 ? `: ${interrupted.join(', ')}` : '') +
        '\n',
    );
  }
  write(`resume with: ${resume}\n`);
  // Lock cleanup above follows the root's liveness alone; the exit code also
  // reflects whether the rest of the tree was reached.
  return dead && killError === undefined ? 0 : 1;
}

/** Tasks the run left `running`, or undefined if its state cannot be read. */
function interruptedTasks(cwd: string, stateDir: string, runId: string): string[] | undefined {
  try {
    const run = readRunRecord(cwd, stateDir);
    if (!run || run.runId !== runId) return undefined;
    return Object.entries(run.tasks)
      .filter(([, task]) => task.status === 'running')
      .map(([id]) => id);
  } catch {
    return undefined;
  }
}
