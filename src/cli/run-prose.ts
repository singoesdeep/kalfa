import { costCaveat, costLabel } from '../board/board.js';
import { tasksRootFor } from '../runner/lanes.js';
import type { RunnerOptions, RunSummary } from '../runner/runner.js';
import type { Workspace } from '../runner/workspace.js';
import { repoRelative } from '../state/dir.js';
import type { RunRecord } from '../types.js';

export function writeRunStart(
  out: (text: string) => void,
  run: Pick<RunnerOptions, 'cwd' | 'runId' | 'plan' | 'config' | 'journal'>,
  workspace: Workspace,
): void {
  const { cwd, runId, plan, config, journal } = run;
  out(`kalfa run ${runId}\n${plan.goal}\n`);
  if (workspace.mode === 'worktree') {
    out(`worktree ${workspace.workDir} (${workspace.action}) on ${workspace.branch} — your checkout is not touched\n`);
    if (config.policy.parallel > 1) {
      out(
        `parallel up to ${config.policy.parallel} tasks — each in a worktree under ${tasksRootFor(workspace.workDir)}` +
          `${config.isolation.setup.length > 0 ? `, set up with ${config.isolation.setup.join(' && ')}` : ''}\n`,
      );
    }
  }
  out(`events in ${repoRelative(cwd, journal.path)} · follow with: kalfa status --watch\n\n`);
}

export function writeRunTotals(
  out: (text: string) => void, summary: RunSummary, record: RunRecord, startedAt: number,
): void {
  const { counts } = summary;
  out(
    `\n${counts.done} done, ${counts.blocked} blocked, ${counts.skipped} skipped` +
      (counts.running > 0 ? `, ${counts.running} interrupted (a resume restarts them)` : '') +
      `  ·  ${costLabel(summary.costUsd, record, (n) => `$${n.toFixed(4)}`)}` +
      `  ·  ${((Date.now() - startedAt) / 1000).toFixed(1)}s\n`,
  );
  const caveat = costCaveat(record);
  if (caveat) out(`${caveat}\n`);
}
