import { randomUUID } from 'node:crypto';
import { mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import type { AutopilotConfig } from '../config/schema.js';
import type { LedgerEntry } from '../followup/ledger.js';
import { checkedTreePath } from '../git/tree-path.js';
import type { Plan } from '../plan/schema.js';
import { STATE_DIR } from '../state/dir.js';

export type EndReason =
  | 'interrupted' | 'provider_unavailable' | 'run_stopped' | 'converged'
  | 'max_rounds' | 'stalled' | 'cost' | 'followup_failed';

export interface AutoRound {
  runId: string;
  branch: string;
  parentRunId?: string;
  startPoint: string;
  worktree: string;
  status: 'pending' | 'running' | 'finished' | 'interrupted' | 'stopped';
  costUsd: number;
  done: number;
  blocked: { taskId: string; reason?: string; parked?: string }[];
  protected: { taskId: string; paths: string[] }[];
  raised: number;
  fixed: number;
  rejected: number;
  open: Record<LedgerEntry['severity'], number>;
  openAtThreshold: number;
  openIds: string[];
  followupBase?: string;
  followupCommit?: string;
}

export interface ChainState {
  chainId: string;
  startedAt: string;
  settings: AutopilotConfig;
  maxFindingsPerTask: number;
  branchTemplate: string;
  baseBranch?: string;
  baseCommit: string;
  planPath: string;
  /**
   * Round zero's plan as loaded when the chain started. A resume runs this
   * snapshot, not whatever `planPath` holds by then. Absent in chains saved
   * before it was recorded.
   */
  plan?: Plan;
  runs: AutoRound[];
  residual: LedgerEntry[];
  phase: 'run' | 'followup' | 'ended';
  lastStop?: 'interrupted';
  endReason?: Exclude<EndReason, 'interrupted'>;
}

export const autoDir = (cwd: string): string => join(cwd, STATE_DIR, 'auto');

export function writeAtomic(cwd: string, path: string, content: string): void {
  path = checkedTreePath(cwd, resolve(path));
  mkdirSync(dirname(path), { recursive: true });
  const tmp = `${path}.${randomUUID()}.tmp`;
  try {
    writeFileSync(tmp, content, { encoding: 'utf8', flag: 'wx' });
    renameSync(tmp, path);
  } finally {
    rmSync(tmp, { force: true });
  }
}

export function saveChain(cwd: string, chain: ChainState): void {
  writeAtomic(cwd, join(autoDir(cwd), `${chain.chainId}.json`), `${JSON.stringify(chain, null, 2)}\n`);
}

export const isAutoRunId = (id: string): boolean => /^\d{8}-\d{6}$/.test(id);

export function readChainFile(path: string, id: string): ChainState {
  const chain = JSON.parse(readFileSync(path, 'utf8')) as ChainState;
  if (chain?.chainId !== id || typeof chain.startedAt !== 'string' ||
      !Array.isArray(chain.runs) || chain.runs[0]?.runId !== id ||
      !chain.runs.every((run) => typeof run?.runId === 'string' && isAutoRunId(run.runId))) {
    throw new Error(`invalid autopilot chain state at ${path}`);
  }
  return chain;
}

export const newestChainFirst = (a: ChainState, b: ChainState): number =>
  b.startedAt.localeCompare(a.startedAt) || b.chainId.localeCompare(a.chainId);

export function readChains(cwd: string, stateDir = STATE_DIR): ChainState[] {
  const dir = join(cwd, stateDir, 'auto');
  let names: string[];
  try {
    names = readdirSync(dir).filter((name) => /^\d{8}-\d{6}\.json$/.test(name));
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return [];
    throw err;
  }
  return names.map((name) => readChainFile(join(dir, name), name.slice(0, -5))).sort(newestChainFirst);
}
