import { writeFileSync } from 'node:fs';
import { checkedTreePath } from '../git/tree-path.js';
import { topoOrder, type Plan, type Task } from '../plan/schema.js';
import { describeChange } from '../plan/replan.js';
import type { RunRecord, TaskRecord, TaskStatus } from '../types.js';

/**
 * TASKS.md — the board.
 *
 * `.kalfa/state.json` already records everything, but it is JSON in a hidden
 * directory: you cannot glance at it, it does not diff usefully, and no agent
 * is going to read it. The board is the same information rendered for the two
 * readers who actually need it mid-run — you, from another terminal, and the
 * next task, which starts with no memory of the previous ones.
 *
 * It is bounded by design. The decision records grow without limit as a run
 * proceeds; the board is always exactly one row per task, so handing it to a
 * task costs the same on task 30 as on task 1.
 *
 * Written after every status change, so a run killed mid-task still leaves an
 * accurate board behind.
 */

const MARKER: Record<TaskStatus, string> = {
  done: 'x',
  blocked: '!',
  skipped: '-',
  running: '~',
  pending: ' ',
};

const LABEL: Record<TaskStatus, string> = {
  done: 'done',
  blocked: 'blocked',
  skipped: 'skipped',
  running: 'running',
  pending: 'pending',
};

function usd(n: number): string {
  return `$${n.toFixed(4)}`;
}

/**
 * A run total, marked by how far it can be trusted.
 *
 * `~$x` when some of it is an estimate from token counts, `$x+` when some
 * agent reported nothing usable and the figure is a floor, `~$x+` when both.
 * Shared by the board, `kalfa status` and the end-of-run line, so the three
 * cannot disagree about what a number means.
 */
export function costLabel(
  totalUsd: number,
  run: Pick<RunRecord, 'costIncomplete' | 'costEstimated'>,
  format: (n: number) => string = usd,
): string {
  return `${run.costEstimated ? '~' : ''}${format(totalUsd)}${run.costIncomplete ? '+' : ''}`;
}

/** One-line explanation of a costLabel's marks, or undefined when it has none. */
export function costCaveat(run: Pick<RunRecord, 'costIncomplete' | 'costEstimated'>): string | undefined {
  const parts: string[] = [];
  if (run.costEstimated) {
    parts.push(
      'part of this cost is ESTIMATED (~) from token counts and a price table — ' +
        'override `pricing` in kalfa.yaml if your rates differ',
    );
  }
  if (run.costIncomplete) {
    parts.push(
      'part of this cost is UNKNOWN (+): an agent reported neither cost nor usable token counts, ' +
        'so the total is a floor and max_run_cost_usd was enforced against that floor',
    );
  }
  return parts.length > 0 ? parts.join('; ') : undefined;
}

/** Last attempt's outcome, which is what you want to know about a failure. */
function lastFailure(record: TaskRecord | undefined): string {
  const last = record?.attempts[record.attempts.length - 1];
  if (!last) return '';
  if (last.stoppedBy === 'cost_ceiling') return 'stopped by the cost ceiling before review';
  if (last.landing === 'conflict') return 'passed, then conflicted with work that landed while it ran';
  if (last.landing === 'reverted') return 'passed, landed, failed the gates on the combined tree, and was reverted';
  switch (last.outcome) {
    case 'gate_failed': {
      const failed = last.gates.filter((g) => !g.ok && !g.skipped).map((g) => g.name);
      return failed.length > 0 ? `gate \`${failed.join('`, `')}\` failed` : 'a gate failed';
    }
    case 'review_failed':
      return last.blockingFindings > 0
        ? `${last.blockingFindings} blocking review finding${last.blockingFindings === 1 ? '' : 's'}`
        : 'the reviewer could not be read';
    case 'agent_failed':
      return 'the worker did not complete';
    case 'passed':
      return '';
  }
}

/**
 * Tasks a replan took out of the plan that still have history in this run —
 * the task that blocked and caused it, above all.
 *
 * The revised plan no longer names them, so a board drawn from the plan alone
 * would quietly lose the one row that explains why the plan changed. They are
 * listed after the plan's own tasks, with the status they ended in.
 */
export function retiredWithHistory(plan: Plan, run: RunRecord): Task[] {
  const inPlan = new Set(plan.tasks.map((t) => t.id));
  const seen = new Set<string>();
  const out: Task[] = [];
  for (const replan of run.replans ?? []) {
    for (const task of replan.retired ?? []) {
      if (inPlan.has(task.id) || seen.has(task.id) || !run.tasks[task.id]) continue;
      seen.add(task.id);
      out.push({ id: task.id, title: task.title, details: '', deps: [], files: [], acceptance: [] });
    }
  }
  return out;
}

/** Which revision retired a task, for its row on the board. */
function retiredBy(run: RunRecord, id: string): number | undefined {
  return (run.replans ?? []).find((r) => r.retired?.some((t) => t.id === id))?.revision;
}

export function renderBoard(plan: Plan, run: RunRecord): string {
  const ordered = [...topoOrder(plan), ...retiredWithHistory(plan, run)];
  const counts: Record<TaskStatus, number> = {
    done: 0,
    blocked: 0,
    skipped: 0,
    running: 0,
    pending: 0,
  };
  for (const task of ordered) {
    counts[run.tasks[task.id]?.status ?? 'pending'] += 1;
  }
  const totalCost =
    Object.values(run.tasks).reduce((sum, t) => sum + t.costUsd, 0) +
    (run.replans ?? []).reduce((sum, r) => sum + r.costUsd, 0);
  // Never present a floor, or an estimate, as if it were the bill.
  const totalLabel = costLabel(totalCost, run);

  const summary = [
    `${counts.done}/${ordered.length} done`,
    counts.blocked > 0 ? `${counts.blocked} blocked` : '',
    counts.skipped > 0 ? `${counts.skipped} skipped` : '',
    counts.running > 0 ? `${counts.running} running` : '',
    counts.pending > 0 ? `${counts.pending} pending` : '',
    totalLabel,
  ]
    .filter(Boolean)
    .join(' · ');

  const lines: string[] = [
    `# Tasks`,
    ``,
    `Written by Kalfa. Regenerated on every status change — edits here are lost.`,
    ``,
    `**Goal:** ${plan.goal}`,
    ``,
    `**Run:** \`${run.runId}\`${run.branch ? ` · branch \`${run.branch}\`` : ''} · started ${run.startedAt}`,
    run.finishedAt ? `**Finished:** ${run.finishedAt}` : `**Status:** in progress`,
    ``,
    summary,
    ``,
    ...(run.costIncomplete
      ? [
          `> Costs are a FLOOR, not a total (\`+\`): an agent reported neither its`,
          `> cost nor token counts Kalfa could price, so its spend is missing here.`,
          ``,
        ]
      : []),
    ...(run.costEstimated
      ? [
          `> Costs marked \`~\` include ESTIMATES: codex reports tokens, not dollars,`,
          `> and Kalfa priced them from a table (\`pricing\` in kalfa.yaml). Not a bill.`,
          ``,
        ]
      : []),
    ...(run.parallel && run.parallel > 1
      ? [
          `Up to ${run.parallel} tasks run at once, each in its own worktree, and land on the`,
          `run branch one at a time. This board is rewritten at every landing, block and skip;`,
          `\`kalfa status\` is live.`,
          ``,
        ]
      : []),
    `| # | Task | Status | Attempts | Commit | Cost |`,
    `|---|---|---|---|---|---|`,
  ];

  for (const [i, task] of ordered.entries()) {
    const record = run.tasks[task.id];
    const status = record?.status ?? 'pending';
    const revision = retiredBy(run, task.id);
    const landed = record?.landedOverReview;
    lines.push(
      `| ${i + 1} | \`[${MARKER[status]}]\` ${task.id}: ${task.title} ` +
        `| ${LABEL[status]}${landed ? `, landed over review (${landed.findings.length} blocking)` : ''}${revision !== undefined && !plan.tasks.some((t) => t.id === task.id) ? `, replanned (rev ${revision})` : ''} ` +
        `| ${record?.attempts.length ?? 0} ` +
        `| ${record?.commit ? `\`${record.commit.slice(0, 8)}\`` : '—'} ` +
        `| ${record ? usd(record.costUsd) : '—'} |`,
    );
  }

  const landedTasks = ordered.filter((task) => run.tasks[task.id]?.landedOverReview);
  if (landedTasks.length > 0) {
    lines.push('', '## Landed over review', '');
    for (const task of landedTasks) {
      const { findings, evidenceDir } = run.tasks[task.id]!.landedOverReview!;
      lines.push(
        `### ${task.id}: ${task.title}`,
        '',
        `${findings.length} unresolved blocking finding(s). Evidence in \`${evidenceDir}/\` under the original checkout.`,
        '',
        ...findings.map((finding) => `- ${finding}`),
        '',
      );
    }
  }

  // The plan the run finished on is not the plan it started with. Said up
  // front, change by change, because a plan that changed silently overnight
  // is worse than one that failed loudly.
  const replans = run.replans ?? [];
  if (replans.length > 0) {
    lines.push(
      ``,
      `## Plan revised`,
      ``,
      `A task blocked and the planner was consulted to revise what had not run yet.`,
      `Done tasks were never touched. Each change and its stated reason:`,
      ``,
    );
    for (const replan of replans) {
      if (replan.outcome === 'revised') {
        lines.push(`### Revision ${replan.revision} — after ${replan.trigger.id} blocked`, ``);
        if (replan.summary) lines.push(`${replan.summary}`, ``);
        for (const change of replan.changes) lines.push(`- ${describeChange(change)}`);
        lines.push(``);
        if (replan.planFile) {
          lines.push(
            `Plan: \`${replan.planFile}\`${replan.rationaleFile ? ` · rationale: \`${replan.rationaleFile}\`` : ''} · ${usd(replan.costUsd)}`,
            ``,
          );
        }
        if (replan.warnings && replan.warnings.length > 0) {
          lines.push('```', ...replan.warnings, '```', ``);
        }
      } else {
        lines.push(
          `### Replanning after ${replan.trigger.id} failed`,
          ``,
          `${(replan.error ?? 'no usable revision').split('\n')[0]}`,
          ``,
          `Its dependents were skipped, as they would have been without replanning. ${usd(replan.costUsd)}`,
          ``,
        );
      }
    }
  }

  // Above "Needs you", because a test that moved with the implementation is
  // the thing most worth a human's eyes and the thing least likely to have
  // announced itself as a problem.
  const touchedTests = ordered
    .map((task) => ({ task, files: run.tasks[task.id]?.protectedPaths ?? [] }))
    .filter((entry) => entry.files.length > 0);

  if (touchedTests.length > 0) {
    lines.push(
      ``,
      `## Tests and checks were modified`,
      ``,
      `These tasks changed files that are supposed to be judging the work.`,
      `That is sometimes right and sometimes how a bad change gets through.`,
      `Read these diffs first.`,
      ``,
    );
    for (const { task, files } of touchedTests) {
      const record = run.tasks[task.id];
      lines.push(`### ${task.id}: ${task.title}`, ``);
      for (const file of files) lines.push(`- \`${file}\``);
      lines.push(
        ``,
        record?.commit
          ? `\`git show ${record.commit.slice(0, 8)}\``
          : record?.blockedBranch
            ? `(not landed — the work is on \`${record.blockedBranch}\`)`
            : `(not committed — the work is in the stash)`,
        ``,
      );
    }
  }

  // A reviewer that made a claim about a file the diff never touched is worth
  // a line whether or not the task went on to pass — especially then, because
  // nothing else in the morning would mention it.
  const refuted = ordered
    .map((task) => ({ task, lines: run.tasks[task.id]?.discardedFindings ?? [] }))
    .filter((entry) => entry.lines.length > 0);

  if (refuted.length > 0) {
    lines.push(
      ``,
      `## Review findings the diff did not support`,
      ``,
      `These findings claimed this diff changed a file that \`git\` shows it did`,
      `not touch. They were discarded: they never blocked a task and never cost`,
      `an attempt. Listed because a reviewer inventing a change is a fact about`,
      `the review, not about the code.`,
      ``,
    );
    for (const { task, lines: found } of refuted) {
      lines.push(`### ${task.id}: ${task.title}`, ``);
      for (const line of found) lines.push(`- ${line}`);
      lines.push(``);
    }
  }

  // A run that resolved every task without recording one decision is worth
  // noticing. It means either the spec left nothing to assume — the good case
  // — or assumptions were made and never written down. Kalfa cannot tell which;
  // it can refuse to let the question go unasked.
  const adrs = Object.values(run.tasks).reduce((sum, t) => sum + (t.adrsWritten ?? 0), 0);
  if (counts.done > 0 && adrs === 0) {
    lines.push(
      ``,
      `## No decisions were recorded`,
      ``,
      `${counts.done} task(s) completed and none produced a decision record.`,
      `That is the right outcome if the spec left nothing open. If it did leave`,
      `something open, the assumption was made anyway and is now only visible in`,
      `the diff.`,
      ``,
    );
  }

  const stuck = ordered.filter((task) => {
    const status = run.tasks[task.id]?.status;
    return status === 'blocked' || status === 'skipped';
  });

  if (stuck.length > 0) {
    lines.push(``, `## Needs you`, ``);
    for (const task of stuck) {
      const record = run.tasks[task.id]!;
      lines.push(`### ${task.id}: ${task.title}`, ``);
      lines.push(`- **Status:** ${LABEL[record.status]}`);
      if (record.reason) lines.push(`- **Reason:** ${record.reason}`);
      const failure = lastFailure(record);
      if (failure) lines.push(`- **Last attempt:** ${failure}`);
      // Named here because a blocked task's records are inside the stash, so
      // the reader who goes looking in docs/adr/ finds nothing and concludes
      // the worker never reasoned about it. It usually did — at length.
      if (record.adrsWritten) {
        lines.push(
          `- **Decisions recorded:** ${record.adrsWritten} — its own account of why, ` +
            `${record.stashRef ? 'inside the stash below' : record.blockedBranch ? 'on the branch below' : 'in `docs/adr/`'}`,
        );
      }
      if (record.blockedBranch) {
        lines.push(
          `- **Abandoned work:** committed to branch \`${record.blockedBranch}\` — ` +
            `\`git log -p ${run.branch ?? 'HEAD'}..${record.blockedBranch}\` to read it, ` +
            `\`git cherry-pick ${run.branch ?? 'HEAD'}..${record.blockedBranch}\` to bring it over`,
        );
      }
      if (record.stashRef) {
        lines.push(
          `- **Abandoned work:** parked in stash \`${record.stashRef.slice(0, 8)}\` — ` +
            `\`git stash list\` to find it, \`git stash apply\` to bring it back`,
        );
      }
      lines.push(``);
    }
  }

  // `running` on a finished run is a task interrupted in a parallel lane; a
  // resume restarts it. Mid-run it is simply running, and not outstanding.
  const resumable =
    counts.pending > 0 || counts.blocked > 0 || counts.skipped > 0 || (Boolean(run.finishedAt) && counts.running > 0);
  lines.push(
    // A heading directly after a table row is not a heading in strict
    // Markdown; it renders as another row of the table.
    ``,
    `## Next`,
    ``,
    ...(resumable
      ? [
          `- \`kalfa run --run-id ${run.runId}\` — retry what is unfinished; done tasks are skipped`,
          run.activePlan
            ? // A resume follows the run's own revision; an edited plan file is ignored.
              `- This run was replanned: a resume follows \`${run.activePlan.path}\`, not \`kalfa.plan.json\`. To change the plan by hand, start a new run`
            : `- Fix the plan first if a task blocked because it was wrong, not because it was hard`,
        ]
      : landedTasks.length > 0
        ? []
        : [`- Nothing outstanding. Review the diff: \`git log --oneline\`, \`docs/adr/\`.`]),
    ...(landedTasks.length > 0
      ? [`- Run \`kalfa followup --run-id ${run.runId}\` to plan work on the unresolved review findings.`]
      : []),
    ``,
  );

  return lines.join('\n');
}

export function writeBoard(cwd: string, plan: Plan, run: RunRecord): void {
  writeFileSync(checkedTreePath(cwd, 'TASKS.md'), renderBoard(plan, run), 'utf8');
}

/**
 * One line per task, for the terminal. Same data, no markdown.
 *
 * `interrupted`: no process is running this run any more, so a task still
 * marked `running` is not running — it is interrupted, and a resume restarts
 * it. Off by default, which is the board as it has always been.
 */
export function renderBoardPlain(plan: Plan, run: RunRecord, opts: { interrupted?: boolean } = {}): string {
  const label = (status: TaskStatus): string =>
    status === 'running' && opts.interrupted ? 'interrupted' : LABEL[status];
  const retired = retiredWithHistory(plan, run);
  const ordered = [...topoOrder(plan), ...retired];
  const width = Math.max(...ordered.map((t) => t.id.length));
  const lines = ordered.map((task) => {
    const record = run.tasks[task.id];
    const status = record?.status ?? 'pending';
    const attempts = record && record.attempts.length > 1 ? `  (${record.attempts.length} attempts)` : '';
    const commit = record?.commit ? `  ${record.commit.slice(0, 8)}` : '';
    // Carried into the terminal view too: a task that rewrote a test is the
    // one thing worth noticing at a glance, not only in the markdown board.
    const tests = record?.protectedPaths?.length ? '  [tests modified]' : '';
    const revision = retired.includes(task) ? retiredBy(run, task.id) : undefined;
    const replanned = revision !== undefined ? `  [replanned, rev ${revision}]` : '';
    const parked = status === 'blocked' && record?.blockedBranch ? `  [work on ${record.blockedBranch}]` : '';
    const landed = record?.landedOverReview;
    const churn = landed ? `  [landed over review, ${landed.findings.length} blocking]` : '';
    return `  [${MARKER[status]}] ${task.id.padEnd(width)}  ${label(status).padEnd(8)}${commit}${attempts}${tests}${replanned}${parked}${churn}  ${task.title}`;
  });
  // Every running task, with where it is running: with parallel lanes there
  // can be several, each in a worktree of its own.
  const running = ordered.filter((t) => run.tasks[t.id]?.status === 'running');
  if (running.length > 1 || running.some((t) => run.tasks[t.id]?.worktree)) {
    lines.push('', `  ${opts.interrupted ? 'interrupted' : 'running now'}: ${running.length}`);
    for (const task of running) {
      const where = run.tasks[task.id]?.worktree;
      lines.push(`    ${task.id}${where ? `  ${where}` : ''}`);
    }
  }
  const replans = run.replans ?? [];
  if (replans.length > 0) {
    const revised = replans.filter((r) => r.outcome === 'revised').length;
    lines.push(
      '',
      `  plan revised ${revised} time(s)` +
        (revised < replans.length ? `, ${replans.length - revised} replan(s) failed` : '') +
        ' — see "Plan revised" in TASKS.md',
    );
  }
  return lines.join('\n');
}
