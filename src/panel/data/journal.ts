import { join } from 'node:path';
import { JournalTail, describe, type JournalTailRead } from '../../cli/watch.js';
import type { JournalEvent } from '../../journal/journal.js';
import type { SseStream } from '../sse.js';

/**
 * The journal as the panel serves it (ADR 0040, ADR 0042).
 *
 * Every event gets a `seq`: its 1-based position among the valid events of
 * `.kalfa/journal.jsonl`, read by the same `JournalTail` that
 * `kalfa status --watch` uses. `GET /api/journal?after=n` returns the events
 * with `seq > n`, and the stream sends each event with its `seq` as the SSE
 * id, so a client that reconnects can ask for exactly what it missed.
 *
 * A complete line that is not JSON, and an entry that is JSON but not an
 * event — an array, a number, an object with no string `runId` — is not
 * numbered, filtered or described: it is counted and reported as a `problem`,
 * and the entries after it are still served (ADR 0040). An unfinished last
 * line is neither: `JournalTail` holds it back for the next read.
 */
export interface DescribedEvent {
  seq: number;
  event: JournalEvent;
  /** The one-line description `kalfa status --watch` prints; null when it prints none. */
  description: string | null;
}

export function journalPath(cwd: string, stateDir: string): string {
  return join(cwd, stateDir, 'journal.jsonl');
}

/** The fields every journal event has, with the types `describe` and the filters rely on. */
export function isJournalEvent(value: unknown): value is JournalEvent {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false;
  const e = value as Record<string, unknown>;
  return (
    typeof e['at'] === 'string' &&
    typeof e['runId'] === 'string' &&
    typeof e['type'] === 'string' &&
    (e['taskId'] === undefined || typeof e['taskId'] === 'string') &&
    (e['attempt'] === undefined || (typeof e['attempt'] === 'number' && Number.isFinite(e['attempt']))) &&
    (e['phase'] === undefined || typeof e['phase'] === 'string')
  );
}

/**
 * `describe`, never throwing. It trusts the optional fields of each event type
 * (`results` is an array, `over` is a list of strings); an event that is
 * well-formed at the top but odd inside gets no description rather than
 * taking the request or the stream down.
 */
export function describeSafely(event: JournalEvent): string | null {
  try {
    const line = describe(event);
    return typeof line === 'string' ? line : null;
  } catch {
    return null;
  }
}

const described = (seq: number, event: JournalEvent): DescribedEvent => ({
  seq,
  event,
  description: describeSafely(event),
});

export const invalidEntriesProblem = (n: number): string =>
  `${n} journal ${n === 1 ? 'entry is' : 'entries are'} not a valid event and ${n === 1 ? 'was' : 'were'} skipped`;

/** Split what the tail read into valid events and a count of the rest, lines that were not JSON included. */
function sort({ entries, malformed }: JournalTailRead): { events: JournalEvent[]; invalid: number } {
  const events: JournalEvent[] = [];
  let invalid = malformed;
  for (const entry of entries) {
    if (isJournalEvent(entry)) events.push(entry);
    else invalid += 1;
  }
  return { events, invalid };
}

export interface JournalRead {
  events: DescribedEvent[];
  /** Set when some complete lines were not events; null when every line was. */
  problem: string | null;
}

/** Every valid event in the journal, in order. A missing journal is empty; an unreadable one is a problem. */
export function readJournal(cwd: string, stateDir: string, path = journalPath(cwd, stateDir)): JournalRead {
  let entries: JournalTailRead;
  try {
    entries = new JournalTail(path).readDetailed();
  } catch (err) {
    return { events: [], problem: `${stateDir}/journal.jsonl could not be read: ${err instanceof Error ? err.message : String(err)}` };
  }
  const { events, invalid } = sort(entries);
  return {
    events: events.map((e, i) => described(i + 1, e)),
    problem: invalid > 0 ? invalidEntriesProblem(invalid) : null,
  };
}

/** Each run's goal, from its latest `run_start` event (the state file carries none). */
export function goalsByRun(events: readonly DescribedEvent[]): Map<string, string> {
  const goals = new Map<string, string>();
  for (const { event } of events) {
    if (event.type === 'run_start' && typeof event['goal'] === 'string') goals.set(event.runId, event['goal']);
  }
  return goals;
}

export interface StreamOptions {
  cwd: string;
  stateDir: string;
  /** Only events for this run; every event when absent. */
  runId?: string;
  pollMs: number;
  keepAliveMs: number;
}

/**
 * Follow the journal: send every event appended after the client connected.
 *
 * By polling the byte offset, not `fs.watch`, for the reason `JournalTail`
 * gives. The poll timer is cleared when the stream closes — client gone or
 * server closing — so nothing is left running. An appended entry that is not
 * an event is sent as a `problem` event and skipped; nothing a poll does can
 * throw out of the timer. When the tail finds the file shrank and starts over,
 * the numbering starts over with it, so a stream id is always the `seq`
 * `GET /api/journal` gives the same event.
 */
export function followJournal(stream: SseStream, opts: StreamOptions): void {
  const tail = new JournalTail(journalPath(opts.cwd, opts.stateDir));
  // What is already there is history, served by GET /api/journal.
  let seq = 0;
  try {
    seq = sort(tail.readDetailed()).events.length;
  } catch {
    // Unreadable right now; the poll reads it from the start.
  }

  const poll = (): void => {
    if (stream.closed) return;
    try {
      const read = tail.readDetailed();
      if (read.reset) seq = 0;
      const { events, invalid } = sort(read);
      for (const event of events) {
        seq += 1;
        if (opts.runId !== undefined && event.runId !== opts.runId) continue;
        stream.send('journal', described(seq, event), seq);
      }
      if (invalid > 0) stream.send('problem', { problem: invalidEntriesProblem(invalid) });
    } catch {
      // The file went away between its stat and its open, or a write failed
      // on a closing socket: look again next tick.
    }
  };
  const timer = setInterval(poll, opts.pollMs);
  timer.unref();
  stream.onClose(() => clearInterval(timer));
  stream.keepAlive(opts.keepAliveMs);
}
