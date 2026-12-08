import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { z } from 'zod';
import { writeAtomic } from '../auto/state.js';
import { ensureStateDir, STATE_DIR } from '../state/dir.js';
import { makeRunId } from '../state/store.js';
import { GoalSchema } from './schema.js';

/**
 * A queue's progress (docs/QUEUE.md Q2): `.kalfa/queue/<queueId>.json`. The
 * checkout's kalfa.queue.json is never written; `goals` is the working copy.
 */

export const QueueEndReason = z.enum(['no_pending', 'max_goals', 'cost']);
export type QueueEndReason = z.infer<typeof QueueEndReason>;

export const QueueStopReason = z.enum(['provider_unavailable', 'interrupted']);
export type QueueStopReason = z.infer<typeof QueueStopReason>;

export const QueueStateSchema = z.object({
  version: z.literal(1),
  queueId: z.string().regex(/^\d{8}-\d{6}$/),
  startedAt: z.string(),
  baseSha: z.string(),
  baseBranch: z.string(),
  goals: z.array(GoalSchema),
  initialPlan: z.object({
    chainId: z.string(),
    finalBranch: z.string().optional(),
    endReason: z.string(),
    /** What the chain has cost so far, so a resumed chain's total replaces it rather than adding to it. */
    costUsd: z.number().min(0).optional(),
  }).optional(),
  current: z.object({
    goalId: z.string(),
    phase: z.enum(['planning', 'running']),
    chainId: z.string().optional(),
    planCommit: z.string().optional(),
    /** The planner's spend for this goal, so the goal's cost is planning plus its chain's total. */
    planCostUsd: z.number().min(0).optional(),
    /**
     * The planning worktree this queue created for the goal, and the nonce it
     * wrote into that worktree's git admin dir. Only a worktree carrying this
     * token is the queue's to remove or reuse.
     */
    planWorktree: z.object({ path: z.string(), token: z.string() }).optional(),
  }).optional(),
  costUsd: z.number().min(0),
  maxGoals: z.number().int().positive().optional(),
  maxCostUsd: z.number().min(0).optional(),
  endReason: QueueEndReason.optional(),
  lastStop: z.object({ reason: QueueStopReason, detail: z.string() }).optional(),
  finishedAt: z.string().optional(),
  finalBranch: z.string().optional(),
});
export type QueueState = z.infer<typeof QueueStateSchema>;

export const queueDir = (cwd: string): string => join(cwd, STATE_DIR, 'queue');

export function saveQueueState(cwd: string, state: QueueState): void {
  const valid = QueueStateSchema.parse(state);
  ensureStateDir(cwd);
  writeAtomic(cwd, join(queueDir(cwd), `${valid.queueId}.json`), `${JSON.stringify(valid, null, 2)}\n`);
}

/** A queue id that no saved queue uses yet: `makeRunId`, moved on a second at a time. */
export function newQueueId(cwd: string, now = Date.now()): string {
  for (let offset = 0; ; offset += 1000) {
    const id = makeRunId(new Date(now + offset));
    if (!existsSync(join(queueDir(cwd), `${id}.json`))) return id;
  }
}

/** Every saved queue, newest first. A file that does not validate is refused with its path. */
export function readQueues(cwd: string): QueueState[] {
  let names: string[];
  try {
    names = readdirSync(queueDir(cwd)).filter((name) => /^\d{8}-\d{6}\.json$/.test(name));
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return [];
    throw err;
  }
  return names.map((name) => {
    const path = join(queueDir(cwd), name);
    const parsed = QueueStateSchema.safeParse(JSON.parse(readFileSync(path, 'utf8')));
    if (!parsed.success || `${parsed.data.queueId}.json` !== name) throw new Error(`invalid queue state at ${path}`);
    return parsed.data;
  }).sort((a, b) => b.startedAt.localeCompare(a.startedAt) || b.queueId.localeCompare(a.queueId));
}
