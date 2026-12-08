import { openSync, readSync, closeSync, statSync, existsSync } from 'node:fs';
import { join } from 'node:path';
import type { Plan } from '../plan/schema.js';
import type { JournalEvent } from '../journal/journal.js';
import { readRunRecord } from '../state/store.js';
import { StateError, remedyFor } from '../state/schema.js';
import { isProcessAlive, isRunLive, readLock } from '../state/lock.js';
import { readChains } from '../auto/state.js';
import { readQueues } from '../queue/state.js';
import { costLabel, renderBoardPlain } from '../board/board.js';
import { PHASE_LABEL, type Phase, type RunRecord } from '../types.js';

/**
 * Following a run that is happening somewhere else.
 *
 * `kalfa status` answers "where is it now?" once. It does not answer the other
 * half of the unattended bargain — "how will I know when it needs me?" — and
 * an operator away from the terminal was left polling by hand, unable to tell
 * a run that was working from one that had blocked an hour ago.
 *
 * This watches `.kalfa/journal.jsonl`, the same append-only stream the run
 * writes as it goes, and exits when the run reaches a terminal state. It makes
 * no API calls and spends nothing: it reads local files and sleeps.
 *
 * Exit codes, which are the point of it — a script can branch on these:
 *
 *   0  the run finished and every task is done
 *   2  the run finished with blocked or skipped tasks
 *   3  the run stopped without finishing (killed, crashed, machine rebooted)
 *   1  there was nothing to watch
 */

export const WATCH_EXIT = {
  clean: 0,
  nothingToWatch: 1,
  needsYou: 2,
  died: 3,
} as const;

export interface WatchOptions {
  cwd: string;
  plan?: Plan;
  /** Emit the raw journal events instead of prose. */
  json: boolean;
  /** A TTY gets the board redrawn; a pipe gets one line per transition. */
  tty: boolean;
  pollMs?: number;
  write?: (text: string) => void;
  signal?: AbortSignal;
  /** Injection seam for tests; real sleeping otherwise. */
  sleep?: (ms: number) => Promise<void>;
  stateDir?: string;
  /** Injection seam for tests: is this pid running? The real check otherwise. */
  isAlive?: (pid: number) => boolean;
}

export async function watchRun(opts: WatchOptions): Promise<number> {
  const write = opts.write ?? ((text: string): void => void process.stdout.write(text));
  // NOT unref'd. This timer is the poll loop, and everything else in the loop
  // is synchronous — an unref'd timer refs nothing, so node found an empty
  // event loop and exited. Observed against a live run: `status --watch`
  // printed the backlog, returned 0 one second in, and left the run going.
  // Exit 0 means "finished, every task done", so the watcher was not merely
  // giving up early, it was reporting success over a build still running.
  //
  // Every test injects its own `sleep`, which is why 335 of them passed over
  // it. See the test that calls this with the real one.
  const sleep = opts.sleep ?? ((ms: number): Promise<void> => new Promise((r) => setTimeout(r, ms)));
  const pollMs = opts.pollMs ?? 1000;
  const stateDir = opts.stateDir ?? '.kalfa';

  let initial: RunRecord | undefined;
  try {
    initial = readRunRecord(opts.cwd, stateDir);
  } catch (err) {
    if (!(err instanceof StateError)) throw err;
    write(`kalfa: ${err.message}\n  ${remedyFor(err.problem)}\n`);
    return WATCH_EXIT.nothingToWatch;
  }
  if (!initial) {
    write('kalfa: no run state found — nothing has been run in this repository yet\n');
    return WATCH_EXIT.nothingToWatch;
  }

  const runId = initial.runId;
  const chain = readChains(opts.cwd, stateDir).find((candidate) => candidate.runs.some((round) => round.runId === runId));
  const chainRuns = new Set(chain?.runs.map((round) => round.runId));
  // The queue this chain runs a goal (or the initial plan) for, if any: its
  // queue_* events belong to what is being watched.
  const queueId = chain ? queueOf(opts.cwd, chain.chainId) : undefined;
  let autoEnd: unknown;
  const matches = (event: JournalEvent): boolean => {
    if (queueId && event.type.startsWith('queue_') && event.queueId === queueId) return true;
    if (!chain) return event.runId === runId;
    if (event.chainId === chain.chainId) {
      if (event.type === 'auto_round') chainRuns.add(event.runId);
      if (event.type === 'auto_end') autoEnd = event.reason;
      return true;
    }
    return chainRuns.has(event.runId);
  };
  const liveOptions = { stateDir, ...(opts.isAlive ? { isAlive: opts.isAlive } : {}) };
  const journalPath = join(opts.cwd, stateDir, 'journal.jsonl');
  const reader = new JournalTail(journalPath);
  const printer = new TransitionPrinter(write, opts, runId);

  // Catch up first. Starting from the end would be wrong: the whole reason to
  // attach to a running build is to find out where it got to, and half of that
  // answer is already in the file.
  for (const event of reader.read()) {
    if (matches(event)) printer.catchUp(event);
  }
  printer.endCatchUp(initial);

  for (;;) {
    if (opts.signal?.aborted) return WATCH_EXIT.nothingToWatch;

    let chainLive = false;
    if (chain) {
      const lock = readLock(opts.cwd, stateDir);
      if (lock?.command === 'kalfa auto' && !chainRuns.has(lock.runId)) {
        const latest = readChains(opts.cwd, stateDir).find((candidate) => candidate.chainId === chain.chainId);
        for (const round of latest?.runs ?? []) chainRuns.add(round.runId);
      }
      chainLive = Boolean(lock && chainRuns.has(lock.runId) && (opts.isAlive ?? isProcessAlive)(lock.pid));
    }

    // The owner appends auto_end before releasing its lock. Read after the
    // liveness check so a final event cannot be overtaken by the lock release.
    for (const event of reader.read()) {
      if (matches(event)) printer.live(event);
    }

    if (chain) {
      if (autoEnd && autoEnd !== 'interrupted') {
        return autoEnd === 'converged' || autoEnd === 'max_rounds' || autoEnd === 'cost' || autoEnd === 'stalled'
          ? WATCH_EXIT.clean : WATCH_EXIT.needsYou;
      }
      if (!chainLive) {
        if (!opts.json) write(`autopilot ${chain.chainId} is no longer running. Resume with: kalfa auto --resume\n`);
        return WATCH_EXIT.died;
      }
      await sleep(pollMs);
      continue;
    }

    // The run owns this file and is rewriting it underneath us. A read that
    // comes back unreadable here is the watcher's problem to survive, not to
    // report: fall back to the last good record and look again next tick.
    let record = initial;
    try {
      record = readRunRecord(opts.cwd, stateDir) ?? initial;
    } catch (err) {
      if (!(err instanceof StateError)) throw err;
    }
    if (printer.sawRunEnd || record.finishedAt) {
      return report(write, opts, record);
    }
    // A run that is neither finished nor holding its lock is gone: killed,
    // crashed, or the machine rebooted under it. Waiting forever for an event
    // that will never arrive is the one failure mode a watcher must not have.
    if (!isRunLive(opts.cwd, runId, liveOptions)) {
      write(`\nrun ${runId} is no longer running and never finished.\n`);
      write(`resume it with: kalfa run --run-id ${runId}\n`);
      return WATCH_EXIT.died;
    }

    await sleep(pollMs);
  }
}

function report(write: (text: string) => void, opts: WatchOptions, record: RunRecord): number {
  const counts = { done: 0, blocked: 0, skipped: 0, running: 0, pending: 0 };
  for (const task of Object.values(record.tasks)) counts[task.status] += 1;

  if (opts.plan && !opts.json) {
    write(`\n${renderBoardPlain(opts.plan, record)}\n`);
  }
  if (!opts.json) {
    const cost = Object.values(record.tasks).reduce((sum, t) => sum + t.costUsd, 0);
    write(
      `\nrun ${record.runId} finished — ${counts.done} done, ${counts.blocked} blocked, ` +
        `${counts.skipped} skipped  ·  ${costLabel(cost, record)}\n`,
    );
    if (record.stoppedEarly) write(`stopped early: ${record.stoppedEarly}\n`);
    if (record.worktree) write(`worktree ${record.worktree}  branch ${record.branch ?? '?'}\n`);
    if (counts.blocked + counts.skipped > 0) {
      write(`read ${record.worktree ? 'BLOCKED.md in the worktree' : 'BLOCKED.md'} for what needs you\n`);
    }
    // Still `running` once the run has ended: interrupted in a parallel lane.
    if (counts.running > 0) {
      write(`${counts.running} task(s) were interrupted mid-task — resume with: kalfa run --run-id ${record.runId}\n`);
    }
  }

  return counts.blocked + counts.skipped + counts.running > 0 ? WATCH_EXIT.needsYou : WATCH_EXIT.clean;
}

export interface JournalTailRead {
  /** Each complete line that parsed as JSON, in order. Not validated beyond that. */
  entries: unknown[];
  /** Complete, non-blank lines that were not JSON. An unfinished last line is not counted: it is held back. */
  malformed: number;
  /** True when the file had shrunk since the previous read, so this read started again from byte zero. */
  reset: boolean;
}

/**
 * How many of the bytes last consumed a read checks again before it trusts
 * its offset (ADR 0094): enough to cover the end of the last line read, which
 * carries its own timestamp.
 */
export const JOURNAL_CHECKPOINT_BYTES = 256;

/**
 * Read whatever has been appended since last time.
 *
 * By byte offset rather than by watching the file: `fs.watch` semantics differ
 * enough across platforms and network filesystems that a missed notification
 * would silently stall the watcher, and the file is append-only, so an offset
 * is both correct and cheap. A file that shrank was rotated or replaced, and
 * is re-read from the start. So is one whose last consumed bytes changed: it
 * was rewritten in place, to the same size or larger (ADR 0094).
 *
 * The unfinished last line is held back as bytes, not text, so a read that
 * ends inside a multibyte character does not decode half of it.
 */
export class JournalTail {
  private offset = 0;
  private partial: Buffer = Buffer.alloc(0);
  /** The last bytes before `offset`, at most JOURNAL_CHECKPOINT_BYTES of them. */
  private checkpoint: Buffer = Buffer.alloc(0);
  private resetPending = false;

  constructor(private readonly path: string) {}

  read(): JournalEvent[] {
    return this.readDetailed().entries as JournalEvent[];
  }

  /**
   * `read`, also saying what it skipped and whether it started over. A reset
   * is reported even when the shrunken file holds nothing new yet.
   */
  readDetailed(): JournalTailRead {
    const out: JournalTailRead = { entries: [], malformed: 0, reset: false };
    if (!existsSync(this.path)) return out;

    let size: number;
    try {
      size = statSync(this.path).size;
    } catch {
      return out;
    }
    // Keep an observed shrink across failed polls, even if the file grows
    // past the old offset before it can be read again.
    if (size < this.offset) this.resetPending = true;
    if (size === this.offset && this.checkpoint.length === 0 && !this.resetPending) return out;

    let offset: number;
    let partial: Buffer;
    let checkpoint: Buffer;
    let chunk: Buffer;
    let fd: number;
    try {
      fd = openSync(this.path, 'r');
    } catch (err) {
      // Gone between the stat and the open: nothing to read this time.
      if ((err as NodeJS.ErrnoException).code === 'ENOENT') return out;
      throw err;
    }
    try {
      // The bytes already consumed must still be there: a file rewritten in
      // place to the same size or larger shows no shrink to notice.
      if (!this.resetPending && this.checkpoint.length > 0) {
        const seen = Buffer.alloc(this.checkpoint.length);
        const bytes = readSync(fd, seen, 0, seen.length, this.offset - seen.length);
        if (bytes !== seen.length || !seen.equals(this.checkpoint)) this.resetPending = true;
      }
      out.reset = this.resetPending;
      offset = out.reset ? 0 : this.offset;
      partial = out.reset ? Buffer.alloc(0) : this.partial;
      checkpoint = out.reset ? Buffer.alloc(0) : this.checkpoint;
      if (size === offset && !out.reset) return out;

      const length = Math.max(0, size - offset);
      chunk = Buffer.allocUnsafe(length);
      const bytes = length > 0 ? readSync(fd, chunk, 0, length, offset) : 0;
      chunk = chunk.subarray(0, bytes);
      offset += bytes;
    } finally {
      closeSync(fd);
    }

    const pending = Buffer.concat([partial, chunk]);
    // A run appending as we read leaves the last line half-written; hold it
    // back rather than dropping the event it will become. A newline byte
    // never occurs inside a multibyte UTF-8 character, so this cut is safe.
    const end = pending.lastIndexOf(0x0a) + 1;
    const lines = pending.subarray(0, end).toString('utf8').split('\n');

    for (const line of lines) {
      if (!line.trim()) continue;
      try {
        out.entries.push(JSON.parse(line));
      } catch {
        out.malformed += 1;
      }
    }
    const consumed = Buffer.concat([checkpoint, chunk]);
    this.offset = offset;
    this.partial = Buffer.from(pending.subarray(end));
    this.checkpoint = Buffer.from(consumed.subarray(Math.max(0, consumed.length - JOURNAL_CHECKPOINT_BYTES)));
    this.resetPending = false;
    return out;
  }
}

/**
 * One line per thing that changed.
 *
 * Not a board redrawn on a timer: a pipe, a CI log or a file being tailed
 * wants transitions, and dumping the whole board every second makes the one
 * line that mattered impossible to find. A TTY gets the board once, at the
 * end, when it is worth reading.
 */
class TransitionPrinter {
  sawRunEnd = false;
  private caughtUp: JournalEvent[] = [];

  constructor(
    private readonly write: (text: string) => void,
    private readonly opts: WatchOptions,
    private readonly runId: string,
  ) {}

  catchUp(event: JournalEvent): void {
    this.track(event);
    this.caughtUp.push(event);
  }

  /** Summarise the backlog, then start printing live. */
  endCatchUp(record: RunRecord): void {
    if (this.opts.json) {
      for (const event of this.caughtUp) this.write(`${JSON.stringify(event)}\n`);
      this.caughtUp = [];
      return;
    }

    const done = Object.values(record.tasks).filter((t) => t.status === 'done').length;
    const total = Object.keys(record.tasks).length;
    this.write(`watching run ${this.runId}${record.branch ? ` on ${record.branch}` : ''}\n`);
    // More than one at once, with parallel lanes: say which, so the lines
    // that follow — each tagged with its task — have somewhere to belong.
    const running = Object.values(record.tasks).filter((t) => t.status === 'running').map((t) => t.id);
    if (record.parallel && record.parallel > 1) {
      this.write(`up to ${record.parallel} tasks at once${running.length > 0 ? ` — running now: ${running.join(', ')}` : ''}\n`);
    }
    if (this.caughtUp.length > 0) {
      this.write(`${this.caughtUp.length} events so far, ${done}/${total || '?'} tasks done\n`);
      // The tail of the backlog, so an operator attaching mid-run sees where
      // it actually is rather than only what happens next.
      for (const [index, event] of this.caughtUp.entries()) {
        if (index < this.caughtUp.length - 5 &&
            !event.type.startsWith('auto_') && !event.type.startsWith('queue_') &&
            !event.type.startsWith('provider_')) continue;
        const line = describe(event);
        if (line) this.write(`  ${line}\n`);
      }
    }
    this.write('\n');
    this.caughtUp = [];
  }

  /**
   * A resume writes a fresh `run_start` after the previous `run_end` under
   * the same run id. Only the latest of the two says whether it is over.
   */
  private track(event: JournalEvent): void {
    if (event.type === 'run_end') this.sawRunEnd = true;
    else if (event.type === 'run_start') this.sawRunEnd = false;
  }

  live(event: JournalEvent): void {
    this.track(event);
    if (this.opts.json) {
      this.write(`${JSON.stringify(event)}\n`);
      return;
    }
    const line = describe(event);
    if (line) this.write(`${event.at.slice(11, 19)}  ${line}\n`);
  }
}

/** The queue whose goal or initial plan ran this chain, if any; an unreadable queue counts as none. */
function queueOf(cwd: string, chainId: string): string | undefined {
  try {
    return readQueues(cwd).find((queue) => queue.initialPlan?.chainId === chainId ||
      queue.goals.some((goal) => goal.chainId === chainId))?.queueId;
  } catch {
    return undefined;
  }
}

/** One line for an event, or nothing when it adds no information. */
export function describe(event: JournalEvent): string | undefined {
  const where = event.taskId
    ? `${event.taskId}${event.attempt ? `/${String(event.attempt)}` : ''}`
    : '';
  const field = (name: string): string | undefined => {
    const value = event[name];
    return typeof value === 'string' ? value : undefined;
  };

  switch (event.type) {
    case 'auto_start':
      return `autopilot ${field('chainId')} started`;
    case 'auto_round':
      return `autopilot ${field('chainId')} round ${String(event['round'])} · run ${event.runId} on ${field('branch')}` +
        (field('parentRunId') ? ` · follows ${field('parentRunId')}` : '');
    case 'auto_followup':
      return `autopilot ${field('chainId')} planned ${String(event['tasksPlanned'])} follow-up task(s) for ${event.runId}`;
    case 'auto_end':
      return `autopilot ${field('chainId')} ended · ${field('reason')}` +
        (field('finalBranch') ? ` · ${field('finalBranch')}` : '');
    case 'queue_start':
      return `queue ${field('queueId')} started · ${String(event['goals'])} pending goal(s)`;
    case 'queue_goal':
      return `queue ${field('queueId')} · goal ${field('goalId')} · ${field('phase')}` +
        (field('reason') ? ` — ${(field('reason') ?? '').split('\n')[0]}` : '');
    case 'queue_end':
      return `queue ${field('queueId')} ended · ${field('reason')} · ` +
        `${String(event['done'] ?? 0)} done, ${String(event['failed'] ?? 0)} failed · ${field('finalBranch') ?? 'no branch'}`;
    case 'run_start':
      return (
        `run started — ${String(event['total'] ?? '?')} tasks${event['branch'] ? ` on ${String(event['branch'])}` : ''}` +
        `${field('worktree') ? ` in ${field('worktree')}` : ''}`
      );
    case 'setup_started':
      return `setup $ ${field('command') ?? ''}`;
    case 'setup_failed':
      return `SETUP FAILED — ${(field('error') ?? '').split('\n')[0]}`;
    case 'task_start':
      return `${where} start — ${field('title') ?? ''}`;
    case 'attempt_start':
      return `${where} attempt ${String(event.attempt ?? 1)}`;
    case 'phase':
      return `${where} ${PHASE_LABEL[event.phase as Phase] ?? String(event.phase)}${
        field('detail') ? ` — ${field('detail')}` : ''
      }`;
    case 'command_started':
      return `${where} $ ${field('command') ?? field('name') ?? ''}`;
    case 'command_finished':
      return `${where} ${field('name') ?? ''} ${event['ok'] ? 'ok' : 'FAILED'}`;
    case 'agent_done':
      return `${where} builder ${event['ok'] ? 'ok' : 'FAILED'}`;
    case 'gates_done': {
      const results = (event['results'] as Array<{ name: string; ok: boolean; skipped?: boolean }>) ?? [];
      const failed = results.filter((g) => !g.ok && !g.skipped).map((g) => g.name);
      return `${where} gates ${failed.length === 0 ? 'pass' : `FAIL — ${failed.join(', ')}`}`;
    }
    case 'review_done':
      return `${where} review ${
        field('error') ? `ERROR ${field('error')?.slice(0, 80)}` : `${String(event['blocking'] ?? 0)} blocking`
      }`;
    case 'review_claims_discarded': {
      const findings = (event['findings'] as unknown[]) ?? [];
      return `${where} review ${findings.length} finding(s) discarded — not supported by the diff`;
    }
    case 'agent_note':
      return `${where} ! ${field('name') ?? ''}: ${field('note') ?? ''}`;
    case 'chain_ancestor_missing':
      return `${where} warning: ancestor run ${field('ancestor') ?? ''} has no readable state — counted as $0 toward the chain cap`;
    case 'retry_decision':
      return `${where} retrying${event['causedBy'] ? ` — evidence ${String(event['causedBy'])}/` : ''}`;
    case 'task_done':
      return `${where} DONE${event['commit'] ? ` ${String(event['commit']).slice(0, 8)}` : ''}`;
    case 'task_blocked':
      return `${where} BLOCKED — ${field('reason') ?? ''}`;
    case 'task_skipped':
      return `${where} SKIPPED — ${field('reason') ?? ''}`;
    case 'plan_revised':
      return `${where} plan revised (rev ${String(event['revision'] ?? '?')}) — ${
        ((event['changes'] as unknown[]) ?? []).length
      } change(s)`;
    case 'replan_failed':
      return `${where} replanning failed — dependents will be skipped`;
    // Parallel lanes. Every one names its task, so interleaved lines stay legible.
    case 'task_worktree':
      return `${where} worktree ${field('worktree') ?? ''}`;
    case 'task_landed': {
      const over = (event['over'] as string[] | undefined) ?? [];
      return `${where} LANDED${event['commit'] ? ` ${String(event['commit']).slice(0, 8)}` : ''}${
        over.length > 0 ? ` on top of ${over.join(', ')}${event['gatesRerun'] ? ' (gates re-run)' : ''}` : ''
      }`;
    }
    case 'landing_conflict':
      return `${where} landing CONFLICT with ${((event['with'] as string[] | undefined) ?? []).join(', ') || 'landed work'} — retrying from the tip`;
    case 'landing_reverted':
      return `${where} landing REVERTED — gates failed on top of ${((event['with'] as string[] | undefined) ?? []).join(', ')}`;
    case 'task_interrupted':
      return `${where} interrupted — left for a resume`;
    case 'task_restarted':
      return `${where} restarted from the run tip — it was interrupted mid-task${
        field('parkedBranch') ? `; its work is on ${field('parkedBranch')}` : ''
      }`;
    case 'lane_failed':
      return `${where} KALFA ERROR — ${field('error') ?? ''}`;
    case 'provider_wait':
      return `${where ? `${where} ` : ''}provider wait: ${field('provider')}: ${field('message')} — ${Number(event['waitMs']) / 1000}s` +
        (field('retryAt') ? `, retry at ${field('retryAt')}` : '');
    case 'provider_unavailable':
      return `${where ? `${where} ` : ''}${field('reason')}`;
    case 'run_end':
      return 'run finished';
    default:
      return undefined;
  }
}
