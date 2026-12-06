import { join } from 'node:path';
import { autoDir, writeAtomic, type ChainState, type EndReason } from './state.js';

const REASONS: Record<EndReason, string> = {
  interrupted: 'interrupted and ready to resume',
  provider_unavailable: 'provider unavailable',
  run_stopped: 'run stopped early',
  converged: 'converged',
  max_rounds: 'follow-up round limit reached',
  stalled: 'open findings stopped decreasing',
  cost: 'chain cost limit reached',
  followup_failed: 'follow-up failed',
};

const inline = (text: string): string => text.replace(/\s+/g, ' ').trim();

export interface AutoSummary {
  chainId: string;
  reason: EndReason;
  rounds: number;
  costUsd: number;
  finalBranch?: string;
  reportPath: string;
  detail?: string;
}

export function writeReport(cwd: string, chain: ChainState, result: AutoSummary): void {
  const { reason, rounds, costUsd, finalBranch, detail } = result;
  const lines = [
    `# ${REASONS[reason]} · ${rounds} follow-up round(s) · $${costUsd.toFixed(4)} · ${finalBranch ?? 'no run branch'}`,
    '',
  ];
  if (detail) lines.push(inline(detail), '');
  if (finalBranch) {
    lines.push('## Take the result', '', '```sh',
      `git log --oneline ${chain.baseCommit}..${finalBranch}`,
      `git diff ${chain.baseCommit}...${finalBranch}`,
      `git merge ${finalBranch}`, '```', '');
  }
  lines.push('## Rounds', '',
    '| Round | Run | Branch | Done | Blocked | Raised | Fixed | Rejected | Cost |',
    '| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |',
  );
  for (const [index, run] of chain.runs.entries()) {
    lines.push(`| ${index} | ${run.runId} | ${run.branch.replaceAll('|', '\\|')} | ${run.done} | ${run.blocked.length} | ${run.raised} | ${run.fixed} | ${run.rejected} | $${run.costUsd.toFixed(4)} |`);
  }
  lines.push('', '## Blocked tasks', '');
  const blocked = chain.runs.flatMap((run) => run.blocked.map((task) =>
    `- ${run.runId} / ${task.taskId} — ${inline(task.reason ?? 'see BLOCKED.md')} (${task.parked ?? `${run.branch}:BLOCKED.md`})`,
  ));
  lines.push(...(blocked.length ? blocked : ['None.']), '', '## Residual findings', '');
  if (!chain.residual.length) lines.push('None recorded.', '');
  for (const severity of ['blocker', 'major', 'minor']) {
    const findings = chain.residual.filter((finding) => finding.severity === severity);
    if (!findings.length) continue;
    lines.push(`### ${severity}`, '');
    for (const finding of findings) {
      const location = finding.file ? `${finding.file}${finding.line === undefined ? '' : `:${finding.line}`}` : 'no file';
      lines.push(`- ${finding.id} · ${location} · ${inline(finding.message)}`);
    }
    lines.push('');
  }
  lines.push('## Tasks that changed protected paths', '');
  const protectedTasks = chain.runs.flatMap((run, round) => run.protected.map((task) =>
    `- Round ${round} / ${task.taskId} — ${task.paths.join(', ')}`,
  ));
  lines.push(...(protectedTasks.length ? protectedTasks : ['None.']), '');
  writeAtomic(cwd, join(autoDir(cwd), chain.chainId, 'REPORT.md'), lines.join('\n'));
}
