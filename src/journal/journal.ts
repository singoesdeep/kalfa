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
    // JSON: see `redactEvent` and ADRs 0083 and 0093.
    const line = redactEvent(event, this.redactor);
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

/** The part of the Redactor that journal redaction needs. */
export type EventRedactor = Pick<Redactor, 'redact' | 'redactWithCoverage'>;

/**
 * Serialize and redact an event so the result is always one valid JSON line.
 *
 * The serialized line is redacted whole first, as before. Only when that
 * breaks JSON syntax — a pattern matched quotes, a colon or a brace — does
 * redaction go finer. Every value the whole-line pass touched is masked to
 * `[redacted]` first, along with the value of any key it touched — and the
 * key itself unless the match took the whole field — so no later step can
 * restore what a match covered (ADRs 0093 and 0102). The finer pass then
 * redacts each value, then each `"key":value` pair, in its own serialized
 * form, and a pair whose match still crosses syntax keeps its key with the
 * value replaced by `[redacted]`. A match spanning several fields leaves only
 * the masked event's envelope, each part redacted on its own.
 */
export function redactEvent(event: JournalEvent, redactor: EventRedactor): string {
  const redact = (text: string): string => redactor.redact(text).text;
  const serialized = JSON.stringify(event);
  const whole = redact(serialized);
  if (parses(whole)) return whole;
  const masked = maskCovered(serialized, redactor.redactWithCoverage(serialized).covered);
  const finer = JSON.stringify(redactJson(masked, redact));
  const line = redact(finer);
  if (parses(line)) return line;
  const envelope: Record<string, unknown> = { redacted: 'event' };
  for (const key of ['at', 'runId', 'type', 'taskId', 'attempt', 'phase'] as const) {
    if (masked[key] !== undefined) envelope[key] = redactJson(masked[key], redact);
  }
  return JSON.stringify(envelope);
}

/** A parsed JSON value with the offsets of each part in its serialization. */
type SpannedNode =
  | { kind: 'leaf'; span: [number, number]; value: unknown }
  | { kind: 'array'; items: SpannedNode[] }
  | { kind: 'object'; entries: Array<{ key: string; span: [number, number]; valueStart: number; node: SpannedNode }> };

/**
 * The event parsed back from `serialized`, with every primitive whose text
 * intersects a covered range replaced by `[redacted]`, and each entry whose key
 * intersects one masked as `mask` describes. If the offsets cannot be trusted
 * because re-serializing does not reproduce the line, every value is masked.
 */
function maskCovered(serialized: string, covered: Array<[number, number]>): JournalEvent {
  const plain = JSON.parse(serialized) as unknown;
  const { text, node } = spanned(plain, 0);
  const everything: Array<[number, number]> = [[0, serialized.length + 1]];
  const hits: Hits = text === serialized
    ? ([start, end]) => covered.filter(([a, b]) => a < end && start < b)
    : () => everything;
  return mask(node, hits) as JournalEvent;
}

function spanned(value: unknown, offset: number): { text: string; node: SpannedNode } {
  if (Array.isArray(value)) {
    let text = '[';
    const items: SpannedNode[] = [];
    value.forEach((item, i) => {
      if (i > 0) text += ',';
      const inner = spanned(item, offset + text.length);
      text += inner.text;
      items.push(inner.node);
    });
    return { text: `${text}]`, node: { kind: 'array', items } };
  }
  if (value !== null && typeof value === 'object') {
    let text = '{';
    const entries: Array<{ key: string; span: [number, number]; valueStart: number; node: SpannedNode }> = [];
    Object.entries(value).forEach(([key, item], i) => {
      if (i > 0) text += ',';
      const keyText = JSON.stringify(key);
      const span: [number, number] = [offset + text.length, offset + text.length + keyText.length];
      text += `${keyText}:`;
      const valueStart = offset + text.length;
      const inner = spanned(item, valueStart);
      text += inner.text;
      entries.push({ key, span, valueStart, node: inner.node });
    });
    return { text: `${text}}`, node: { kind: 'object', entries } };
  }
  const text = JSON.stringify(value);
  return { text, node: { kind: 'leaf', span: [offset, offset + text.length], value } };
}

/** The covered ranges that intersect `span`. */
type Hits = (span: [number, number]) => Array<[number, number]>;

/**
 * Mask `node` by what the whole-line pass covered (ADRs 0093, 0102, 0109).
 * A match that consumed an entry's whole key and went on into its value was
 * about the field: the key is kept and its value masked. Any other match
 * touching the key, including one that stops at the colon, redacted the key's
 * own text, so the key becomes `[redacted]`; its value is masked whole only
 * when such a match also reached into it.
 */
function mask(node: SpannedNode, hits: Hits): unknown {
  if (node.kind === 'leaf') return hits(node.span).length > 0 ? REDACTED : node.value;
  if (node.kind === 'array') return node.items.map((item) => mask(item, hits));
  const out: Record<string, unknown> = {};
  for (const { key, span, valueStart, node: item } of node.entries) {
    const onKey = hits(span);
    if (onKey.length === 0) {
      defineEntry(out, key, mask(item, hits));
      continue;
    }
    const [start] = span;
    const keepsKey = onKey.every(([a, b]) => a <= start && b > valueStart);
    const reachesValue = onKey.some(([, b]) => b > valueStart);
    defineEntry(out, keepsKey ? key : REDACTED, reachesValue ? REDACTED : mask(item, hits));
  }
  return out;
}

/**
 * Set `key` as an own data property. Plain assignment would run the
 * inherited `__proto__` setter and drop a JSON property of that name.
 */
function defineEntry(out: Record<string, unknown>, key: string, value: unknown): void {
  Object.defineProperty(out, key, { value, enumerable: true, writable: true, configurable: true });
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
      defineEntry(out, key, inner);
    } else if (parses(redactedPair)) {
      for (const [k, v] of Object.entries(JSON.parse(redactedPair) as Record<string, unknown>)) defineEntry(out, k, v);
    } else {
      defineEntry(out, String(redactJson(key, redact)), REDACTED);
    }
  }
  return out;
}
