import { readdirSync, realpathSync } from 'node:fs';
import { join, relative, sep } from 'node:path';
import { isAutoRunId, newestChainFirst, readChainFile, type ChainState } from '../../auto/state.js';
import type { PanelContext } from '../route.js';
import { DOC_LIMIT } from './docs.js';
import { attempt, isProblem, type Field, type Problem } from './field.js';
import { readJournal } from './journal.js';
import { confineExact, inside, notFound, readTextCapped } from './paths.js';

type Repo = Pick<PanelContext, 'cwd' | 'stateDir'>;

function stateFile({ cwd, stateDir }: Repo, ...parts: string[]): string | undefined {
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

export function latestChain(repo: Repo): Field<ChainState> {
  const { chains, problem } = panelChains(repo);
  return chains[0] ?? problem;
}

function reportFile(repo: Repo, id: string): string | undefined {
  return stateFile(repo, 'auto', id, 'REPORT.md');
}

export function autoReport(repo: Repo, id: string) {
  const chain = chainState(repo, id);
  if (!chain || isProblem(chain)) throw notFound('no such autopilot chain');
  const file = reportFile(repo, id);
  if (!file) throw notFound('no report for this autopilot chain');
  return readTextCapped(file, DOC_LIMIT);
}

export function autopilotForRun(repo: Repo, runId: string) {
  const { chains } = panelChains(repo);
  for (const chain of chains) {
    const round = chain.runs.findIndex((run) => run.runId === runId);
    if (round < 0) continue;

    const journal = stateFile(repo, 'journal.jsonl');
    const latestEvent = journal
      ? readJournal(repo.cwd, repo.stateDir, journal).events.findLast(
          ({ event }) => event.type.startsWith('auto_') && event['chainId'] === chain.chainId,
        ) ?? null
      : null;
    return { chainId: chain.chainId, round, latestEvent, hasReport: !!reportFile(repo, chain.chainId) };
  }
  return null;
}
