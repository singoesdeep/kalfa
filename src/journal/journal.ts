import { appendFileSync, existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { checkedTreePath } from '../git/tree-path.js';
import { ensureStateDir } from '../state/dir.js';
import { Redactor } from '../state/redact.js';
import type { Phase } from '../types.js';

/**
 * The morning report.
 *
 * Kalfa's whole bargain is that you trade synchronous approval for
 * asynchronous review. That only works if what happened overnight is legible
 * in five minutes. Three artifacts, each with one job:
 *
 *   docs/adr/         — every decision the worker made instead of asking you
 *   BLOCKED.md        — what it refused to do, and why
 *   .kalfa/journal.jsonl — the machine-readable event log
 */

export interface JournalEvent {
  at: string;
  runId: string;
  type: string;
  taskId?: string;
  /** Present on everything inside a task attempt. */
  attempt?: number;
  /** Which stage of the attempt produced this event. */
  phase?: Phase;
  [key: string]: unknown;
}

export class Journal {
  private readonly journalPath: string;

  constructor(
    private readonly cwd: string,
    private readonly runId: string,
    stateDir = '.kalfa',
    private readonly redactor = new Redactor(),
    private readonly onEvent?: (event: JournalEvent) => void,
  ) {
    this.journalPath = join(ensureStateDir(cwd, stateDir), 'journal.jsonl');
  }

  /** Where the stream lives, so a run can tell an operator what to follow. */
  get path(): string {
    return this.journalPath;
  }

  event(type: string, fields: Record<string, unknown> = {}): void {
    const event: JournalEvent = {
      at: new Date().toISOString(),
      runId: this.runId,
      type,
      ...fields,
    };
    // Redacting the serialized line rather than each field is both simpler and
    // more complete: it cannot miss a secret nested three objects deep in a
    // gate result. JSON escaping does not change the shape of the credentials
    // being matched, so the patterns still hit. A configured pattern may also
    // match JSON syntax (`"max_rounds":6`), so the redacted line is kept valid
    // JSON: see `redactEvent` and ADR 0083.
    const line = redactEvent(event, (text) => this.redactor.redact(text).text);
    appendFileSync(this.journalPath, `${line}
`, 'utf8');
    this.onEvent?.(JSON.parse(line) as JournalEvent);
  }

  /** Read back this run's events, for `kalfa report`. */
  read(): JournalEvent[] {
    if (!existsSync(this.journalPath)) return [];
    return readFileSync(this.journalPath, 'utf8')
      .split('\n')
      .filter((line) => line.trim().length > 0)
      .flatMap((line) => {
        try {
          return [JSON.parse(line) as JournalEvent];
        } catch {
          return [];
        }
      });
  }

  /**
   * Kalfa's own blocked entry. Workers append here too, per the contract.
   *
   * `dir` is the tree the run works in — with worktree isolation, the
   * worktree, while this journal stays in the main checkout's `.kalfa/`.
   * BLOCKED.md is committed on the run branch, so it belongs with the work.
   */
  recordBlocked(
    taskId: string,
    title: string,
    reason: string,
    detail?: string,
    dir: string = this.cwd,
  ): void {
    const entry = [
      '',
      `## ${taskId}: ${title}`,
      `- **When:** ${new Date().toISOString()}`,
      `- **Reason:** ${reason}`,
      ...(detail ? ['', '```', detail.slice(0, 4000), '```'] : []),
      '',
    ].join('\n');
    this.appendBlocked(entry, dir);
  }

  /**
   * Append to BLOCKED.md under whatever entry precedes it — used to say what
   * a replan decided right below the block that caused it.
   */
  appendBlocked(markdown: string, dir: string = this.cwd): void {
    const path = checkedTreePath(dir, 'BLOCKED.md');
    const heading = existsSync(path) ? '' : '# Blocked\n\nTasks Kalfa would not finish on its own. These need you.\n';
    appendFileSync(path, heading + this.redactor.redact(markdown).text, 'utf8');
  }
}

const REDACTED = '[redacted]';

/**
 * Serialize and redact an event so the result is always one valid JSON line.
 *
 * The serialized line is redacted whole first, as before. Only when that
 * breaks JSON syntax — a pattern matched quotes, a colon or a brace — does
 * redaction go finer: each value, then each `"key":value` pair, is redacted in
 * its own serialized form, and a pair whose match still crosses syntax keeps
 * its key with the value replaced by `[redacted]`. A match spanning several
 * fields leaves only the event's envelope, each part redacted on its own.
 */
export function redactEvent(event: JournalEvent, redact: (text: string) => string): string {
  const whole = redact(JSON.stringify(event));
  if (parses(whole)) return whole;
  const finer = JSON.stringify(redactJson(event, redact));
  const line = redact(finer);
  if (parses(line)) return line;
  const envelope: Record<string, unknown> = { redacted: 'event' };
  for (const key of ['at', 'runId', 'type', 'taskId', 'attempt', 'phase'] as const) {
    if (event[key] !== undefined) envelope[key] = redactJson(event[key], redact);
  }
  return JSON.stringify(envelope);
}

function parses(text: string): boolean {
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

function redactJson(value: unknown, redact: (text: string) => string): unknown {
  const serialized = JSON.stringify(value);
  if (serialized === undefined) return value;
  const redacted = redact(serialized);
  if (redacted === serialized) return value;
  if (parses(redacted)) return JSON.parse(redacted);
  if (typeof value === 'string') {
    const raw = redact(value);
    return raw === value ? REDACTED : raw;
  }
  if (Array.isArray(value)) return value.map((item) => redactJson(item, redact));
  if (value === null || typeof value !== 'object') return REDACTED;
  const out: Record<string, unknown> = {};
  for (const [key, item] of Object.entries(value)) {
    const inner = redactJson(item, redact);
    const pair = `{${JSON.stringify(key)}:${JSON.stringify(inner)}}`;
    const redactedPair = redact(pair);
    if (redactedPair === pair) {
      out[key] = inner;
    } else if (parses(redactedPair)) {
      Object.assign(out, JSON.parse(redactedPair));
    } else {
      out[String(redactJson(key, redact))] = REDACTED;
    }
  }
  return out;
}
