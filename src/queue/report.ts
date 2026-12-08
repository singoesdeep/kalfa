import { join } from 'node:path';
import { readChains, writeAtomic, type ChainState } from '../auto/state.js';
import * as git from '../git/git.js';
import type { Goal } from './schema.js';
import { queueDir, type QueueState } from './state.js';

/**
 * `.kalfa/queue/<queueId>/REPORT.md` (docs/QUEUE.md Q2, "Report and status"):
 * written whenever a queue ends or stops resumably.
 */

const REASONS: Record<string, string> = {
  no_pending: 'no pending goals left',
  max_goals: 'goal limit reached',
  cost: 'queue cost limit reached',
  interrupted: 'interrupted and ready to resume',
  provider_unavailable: 'provider unavailable, ready to resume',
};

const inline = (text: string): string => text.replace(/\s+/g, ' ').trim();
const cell = (text: string): string => inline(text).replaceAll('|', '\\|');

/** Goals this queue moved out of pending, in the order it started them. */
export function startedGoals(state: QueueState): Goal[] {
  return state.goals
    .filter((goal) => goal.startedAt !== undefined && goal.startedAt >= state.startedAt)
    .sort((a, b) => a.startedAt!.localeCompare(b.startedAt!));
}

/** Done and failed goals among the ones this queue started. */
export function goalCounts(state: QueueState): { done: number; failed: number } {
  const counts = { done: 0, failed: 0 };
  for (const goal of startedGoals(state)) if (goal.status === 'done' || goal.status === 'failed') counts[goal.status] += 1;
  return counts;
}

/**
 * The branch holding every done goal's work: the latest started goal's branch
 * that still exists, else the initial plan's. Goals stack, so it is the tip.
 */
export function queueFinalBranch(cwd: string, state: QueueState): string | undefined {
  const exists = (branch?: string): string | undefined => branch && git.branchExists(cwd, branch) ? branch : undefined;
  return [...startedGoals(state)].reverse().map((goal) => exists(goal.finalBranch)).find(Boolean)
    ?? exists(state.initialPlan?.finalBranch);
}

export const queueReportPath = (cwd: string, queueId: string): string => join(queueDir(cwd), queueId, 'REPORT.md');

/** Follow-up rounds a chain ran, counted as autopilot counts them for its own summary. */
const roundsOf = (chain: ChainState): number => chain.runs.slice(1).filter((run) => run.status !== 'pending').length;

/** Writes the report and returns its path. */
export function writeQueueReport(cwd: string, state: QueueState): string {
  const reason = state.endReason ?? state.lastStop?.reason ?? 'interrupted';
  const finalBranch = state.finalBranch ?? queueFinalBranch(cwd, state);
  const counts = goalCounts(state);
  const chains = new Map(readChains(cwd).map((chain) => [chain.chainId, chain]));
  const link = (chainId: string): string => `../../auto/${chainId}/REPORT.md`;

  const lines = [
    `# Queue ${state.queueId} · ${REASONS[reason] ?? reason} (${reason})`,
    '',
    `${counts.done} done, ${counts.failed} failed · $${state.costUsd.toFixed(4)}`,
    '',
  ];
  if (state.lastStop && !state.endReason) {
    lines.push(`Stopped: ${inline(state.lastStop.detail)}`, '', 'Continue it with `kalfa auto --queue --resume`.', '');
  }

  lines.push('## Goals', '',
    '| Goal | Status | Rounds | Cost | End reason | Goal text |',
    '| --- | --- | ---: | ---: | --- | --- |');
  for (const goal of state.goals) {
    const chain = goal.chainId ? chains.get(goal.chainId) : undefined;
    const rounds = chain ? String(roundsOf(chain)) : '-';
    const cost = goal.costUsd !== undefined ? `$${goal.costUsd.toFixed(4)}` : '-';
    const end = [goal.endReason, goal.status === 'failed' && goal.reason ? `failed: ${goal.reason}` : undefined]
      .filter(Boolean).join(' · ') || '-';
    lines.push(`| ${goal.id} | ${goal.status} | ${rounds} | ${cost} | ${cell(end)} | ${cell(goal.goal)} |`);
  }
  lines.push('');

  lines.push('## Take the result', '');
  if (finalBranch) {
    lines.push(`Final branch: ${finalBranch}`, '',
      'Goals stack: each goal is planned and run on the branch of the goal before it, so this branch ' +
      "holds every done goal's work.", '',
      '```sh', `git switch ${finalBranch}`, `# or, from your own branch:`, `git merge ${finalBranch}`, '```', '');
  } else {
    lines.push('Final branch: none (no goal left a branch)', '');
  }

  lines.push('## Chain reports', '');
  const reports: string[] = [];
  if (state.initialPlan) {
    reports.push(`- initial plan · chain ${state.initialPlan.chainId}: [REPORT.md](${link(state.initialPlan.chainId)})`);
  }
  for (const goal of state.goals) {
    if (goal.chainId) reports.push(`- ${goal.id} · chain ${goal.chainId}: [REPORT.md](${link(goal.chainId)})`);
  }
  lines.push(...(reports.length ? reports : ['No goal ran a chain.']), '');

  const path = queueReportPath(cwd, state.queueId);
  writeAtomic(cwd, path, lines.join('\n'));
  return path;
}
