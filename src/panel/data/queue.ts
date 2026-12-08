import { existsSync, readdirSync, realpathSync } from 'node:fs';
import { join } from 'node:path';
import { queuePath, readQueue } from '../../queue/file.js';
import type { Queue } from '../../queue/schema.js';
import { QueueStateSchema, type QueueState } from '../../queue/state.js';
import { autoReportAvailable, stateFile, type Repo } from './auto.js';
import { DOC_LIMIT } from './docs.js';
import { attempt, isProblem, type Field } from './field.js';
import { inside, readTextCapped } from './paths.js';

/**
 * `GET /api/queue` (docs/QUEUE.md Q2, "Panel"): the newest goal queue's
 * progress and the checkout's kalfa.queue.json, each a Field (ADR 0030).
 *
 * The state is served as a view built field by field (ADR 0136): the base
 * commit, the initial plan and the planning worktree with its ownership
 * token are resume state, not something the panel shows.
 */

export interface QueueGoalView {
  id: string;
  goal: string;
  status: string;
  finalBranch?: string;
  costUsd?: number;
  endReason?: string;
  reason?: string;
  chainId?: string;
  /** `GET /api/auto/<chainId>/report` would serve this goal's chain report. */
  reportAvailable: boolean;
}

export interface QueueView {
  queueId: string;
  endReason?: string;
  lastStop?: { reason: string; detail: string };
  costUsd: number;
  finalBranch?: string;
  current?: { goalId: string; phase: string; chainId?: string };
  goals: QueueGoalView[];
}

const STATE_NAME = /^\d{8}-\d{6}\.json$/;

/**
 * The newest queue state file's name and absolute path: the greatest queue id
 * (ids are start timestamps) among the regular files directly in
 * `<stateDir>/queue/`, each confined to the repository. A queue directory
 * that is itself a link, or resolves outside the repository, has none.
 */
function newestStateFile(repo: Repo): { name: string; file: string } | null {
  let names: string[];
  try {
    const root = realpathSync(repo.cwd);
    const dir = join(root, repo.stateDir, 'queue');
    if (!inside(root, dir) || realpathSync(dir) !== dir) return null;
    names = readdirSync(dir, { withFileTypes: true })
      .filter((entry) => entry.isFile() && STATE_NAME.test(entry.name))
      .map((entry) => entry.name);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return null;
    throw err;
  }
  for (const name of names.sort().reverse()) {
    const file = stateFile(repo, 'queue', name);
    if (file) return { name, file };
  }
  return null;
}

function readState(name: string, file: string, shown: string): QueueState {
  let raw: unknown;
  try {
    raw = JSON.parse(readTextCapped(file, DOC_LIMIT).text);
  } catch (err) {
    throw new Error(`invalid queue state at ${shown}: ${(err as Error).message}`);
  }
  const parsed = QueueStateSchema.safeParse(raw);
  if (!parsed.success || `${parsed.data.queueId}.json` !== name) throw new Error(`invalid queue state at ${shown}`);
  return parsed.data;
}

function view(repo: Repo, state: QueueState): QueueView {
  return {
    queueId: state.queueId,
    ...(state.endReason !== undefined ? { endReason: state.endReason } : {}),
    ...(state.lastStop ? { lastStop: { reason: state.lastStop.reason, detail: state.lastStop.detail } } : {}),
    costUsd: state.costUsd,
    ...(state.finalBranch !== undefined ? { finalBranch: state.finalBranch } : {}),
    ...(state.current
      ? {
          current: {
            goalId: state.current.goalId,
            phase: state.current.phase,
            ...(state.current.chainId !== undefined ? { chainId: state.current.chainId } : {}),
          },
        }
      : {}),
    goals: state.goals.map((goal) => ({
      id: goal.id,
      goal: goal.goal,
      status: goal.status,
      ...(goal.finalBranch !== undefined ? { finalBranch: goal.finalBranch } : {}),
      ...(goal.costUsd !== undefined ? { costUsd: goal.costUsd } : {}),
      ...(goal.endReason !== undefined ? { endReason: goal.endReason } : {}),
      ...(goal.reason !== undefined ? { reason: goal.reason } : {}),
      ...(goal.chainId !== undefined ? { chainId: goal.chainId } : {}),
      reportAvailable: goal.chainId !== undefined && autoReportAvailable(repo, goal.chainId),
    })),
  };
}

/** The newest queue's progress: `null` when no queue ever ran, a problem when its state does not read. */
export function latestQueue(repo: Repo): Field<QueueView> {
  const found = attempt(() => newestStateFile(repo));
  if (found === null || isProblem(found)) return found;
  const shown = `${repo.stateDir}/queue/${found.name}`;
  const state = attempt(() => readState(found.name, found.file, shown));
  return isProblem(state) ? state : view(repo, state);
}

/** The checkout's kalfa.queue.json: `null` when there is none, a problem when it does not validate. */
export function queueFile(repo: Repo): Field<Queue> {
  if (!existsSync(queuePath(repo.cwd))) return null;
  return attempt(() => readQueue(repo.cwd));
}
