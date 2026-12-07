import { readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { formatValidationErrors } from '../plan/generate.js';
import { QUEUE_FILE, QueueSchema, type Queue } from './schema.js';

/** A queue file that cannot be read or does not validate. It is never rewritten. */
export class QueueFileError extends Error {
  constructor(
    message: string,
    readonly path: string,
  ) {
    super(message);
    this.name = 'QueueFileError';
  }
}

export function queuePath(cwd: string): string {
  return resolve(cwd, QUEUE_FILE);
}

/** Reads and validates the queue file. A missing file is an empty queue. */
export function readQueue(cwd: string): Queue {
  const path = queuePath(cwd);
  let text: string;
  try {
    text = readFileSync(path, 'utf8');
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return { version: 1, goals: [] };
    throw new QueueFileError(`cannot read ${path}: ${(err as Error).message}`, path);
  }
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch (err) {
    throw new QueueFileError(`${path} is not valid JSON: ${(err as Error).message}`, path);
  }
  const parsed = QueueSchema.safeParse(raw);
  if (!parsed.success) {
    throw new QueueFileError(`${path} is not a valid queue file:\n${formatValidationErrors(parsed.error)}`, path);
  }
  return parsed.data;
}

/** Writes the queue atomically: a temp file next to it, then a rename. */
export function writeQueue(cwd: string, queue: Queue): void {
  const path = queuePath(cwd);
  const valid = QueueSchema.parse(queue);
  const tmp = join(cwd, `${QUEUE_FILE}.${process.pid}.tmp`);
  try {
    writeFileSync(tmp, `${JSON.stringify(valid, null, 2)}\n`, 'utf8');
    renameSync(tmp, path);
  } catch (err) {
    rmSync(tmp, { force: true });
    throw err;
  }
}

/** `G` + one more than the highest existing number; `G1` for an empty queue. */
export function nextGoalId(queue: Queue): string {
  const highest = queue.goals.reduce((max, goal) => Math.max(max, Number(goal.id.slice(1))), 0);
  return `G${highest + 1}`;
}
