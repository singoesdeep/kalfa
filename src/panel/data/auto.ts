import { readdirSync, realpathSync, statSync } from 'node:fs';
import { join, relative, sep } from 'node:path';
import { JournalTail } from '../../cli/watch.js';
import type { JournalEvent } from '../../journal/journal.js';
import { isAutoRunId, newestChainFirst, readChainFile, type ChainState } from '../../auto/state.js';
import type { PanelContext } from '../route.js';
import { DOC_LIMIT } from './docs.js';
import { attempt, isProblem, type Field, type Problem } from './field.js';
import { describeSafely, isJournalEvent, type DescribedEvent } from './journal.js';
import { confineExact, inside, notFound, readTextCapped } from './paths.js';

export type Repo = Pick<PanelContext, 'cwd' | 'stateDir'>;

export function stateFile({ cwd, stateDir }: Repo, ...parts: string[]): string | undefined {
  return confineExact(cwd, relative(cwd, join(cwd, stateDir, ...parts)).split(sep).join('/'));
}

function chainState(repo: Repo, id: string): Field<ChainState> {
  if (!isAutoRunId(id)) return null;
  const file = stateFile(repo, 'auto', `${id}.json`);
  return file ? attempt(() => readChainFile(file, id)) : null;
}

function panelChains(repo: Repo): { chains: ChainState[]; problem: Problem | null } {
  const entries = attempt(() => {
    try {
      const root = realpathSync(repo.cwd);
      const dir = join(root, repo.stateDir, 'auto');
      if (!inside(root, dir) || realpathSync(dir) !== dir) return [];
      return readdirSync(dir, { withFileTypes: true });
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === 'ENOENT') return [];
      throw err;
    }
  });
  if (isProblem(entries)) return { chains: [], problem: entries };

  const chains: ChainState[] = [];
  let problem: Problem | null = null;
  for (const entry of entries) {
    if (!entry.isFile() || !entry.name.endsWith('.json')) continue;
    const chain = chainState(repo, entry.name.slice(0, -5));
    if (isProblem(chain)) problem ??= chain;
    else if (chain) chains.push(chain);
  }
  return { chains: chains.sort(newestChainFirst), problem };
}

/**
 * The newest chain, without its round-zero plan snapshot. That snapshot is
 * resume state: it can be a custom plan from outside the repository, and it
 * stays on disk after the source plan is removed, so the panel does not serve it.
 */
export function latestChain(repo: Repo): Field<Omit<ChainState, 'plan'>> {
  const { chains, problem } = panelChains(repo);
  if (!chains[0]) return problem;
  const { plan: _plan, ...chain } = chains[0];
  return chain;
}

function reportFile(repo: Repo, id: string): string | undefined {
  return stateFile(repo, 'auto', id, 'REPORT.md');
}

/** Whether `autoReport` would serve this chain's report: a readable checkpoint and a confined REPORT.md. */
export function autoReportAvailable(repo: Repo, id: string): boolean {
  const chain = chainState(repo, id);
  return !!chain && !isProblem(chain) && !!reportFile(repo, id);
}

export function autoReport(repo: Repo, id: string) {
  const chain = chainState(repo, id);
  if (!chain || isProblem(chain)) throw notFound('no such autopilot chain');
  const file = reportFile(repo, id);
  if (!file) throw notFound('no report for this autopilot chain');
  return readTextCapped(file, DOC_LIMIT);
}

/**
 * The latest autopilot event of each chain in one journal, kept up to date by
 * reading only what was appended since the last look (ADR 0084, ADR 0094). The overview
 * polls every few seconds; rereading and describing the whole journal on each
 * poll to find one event grows with the journal's history.
 */
interface AutoEventIndex {
  tail: JournalTail;
  /** The file the tail is reading, so a journal replaced by another file starts the index over. */
  dev: number;
  ino: number;
  /** How many valid events the tail has read: the `seq` of the last one. */
  seq: number;
  latest: Map<string, { seq: number; event: JournalEvent }>;
}

const autoEventIndexes = new Map<string, AutoEventIndex>();

function latestAutoEvent(path: string, chainId: string): DescribedEvent | null {
  let file: { dev: number; ino: number };
  try {
    file = statSync(path);
  } catch {
    // No journal (or none readable now): nothing to show, and nothing to keep.
    autoEventIndexes.delete(path);
    return null;
  }
  let index = autoEventIndexes.get(path);
  if (!index || index.dev !== file.dev || index.ino !== file.ino) {
    index = { tail: new JournalTail(path), dev: file.dev, ino: file.ino, seq: 0, latest: new Map() };
    autoEventIndexes.set(path, index);
  }
  try {
    const read = index.tail.readDetailed();
    // Truncated, or rewritten in place (ADR 0094): what the index held may be gone.
    if (read.reset) {
      index.seq = 0;
      index.latest.clear();
    }
    for (const entry of read.entries) {
      if (!isJournalEvent(entry)) continue;
      index.seq += 1;
      const id = entry['chainId'];
      if (entry.type.startsWith('auto_') && typeof id === 'string') index.latest.set(id, { seq: index.seq, event: entry });
    }
  } catch {
    // The file went away between its stat and its read: serve what is known,
    // and the tail, which kept its offset, reads the rest next time.
  }
  const found = index.latest.get(chainId);
  return found ? { ...found, description: describeSafely(found.event) } : null;
}

export function autopilotForRun(repo: Repo, runId: string) {
  const { chains } = panelChains(repo);
  for (const chain of chains) {
    const round = chain.runs.findIndex((run) => run.runId === runId);
    if (round < 0) continue;

    const journal = stateFile(repo, 'journal.jsonl');
    const latestEvent = journal ? latestAutoEvent(journal, chain.chainId) : null;
    return { chainId: chain.chainId, round, latestEvent, hasReport: !!reportFile(repo, chain.chainId) };
  }
  return null;
}
