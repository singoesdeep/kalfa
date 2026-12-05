import type { RunnerEvent } from '../runner/runner.js';
import { formatDiscarded } from '../review/claims.js';
import { PHASE_LABEL, type ReviewFinding } from '../types.js';

/**
 * Turning the run's event stream into something a human reads.
 *
 * Three modes, one stream. The default answers "where is it now?" in a line
 * per transition; `--verbose` adds the commands, the builder's tool calls and
 * the gates' live output; `--jsonl` steps out of the way entirely and hands
 * the raw events to whatever is consuming them.
 *
 * Everything that gets shortened here names the file holding the long version.
 * A summary that cannot be checked is worse than no summary — a live run once
 * reported `review 2 blocking` and a truncated cause, and the operator had no
 * way to reach the reviewer's actual words.
 */

export interface RenderOptions {
  verbose: boolean;
  jsonl: boolean;
  write?: (text: string) => void;
}

const seconds = (ms: number): string => `${(ms / 1000).toFixed(1)}s`;
const usd = (n: number): string => `$${n.toFixed(4)}`;

export function createRenderer(opts: RenderOptions): (event: RunnerEvent) => void {
  const out = opts.write ?? ((text: string): void => void process.stdout.write(text));

  if (opts.jsonl) {
    return (event: RunnerEvent): void => {
      // Raw subprocess output is a firehose and is already on disk under the
      // attempt directory; it is only in the stream at all for --verbose.
      if (event.type === 'output' && !opts.verbose) return;
      out(`${JSON.stringify({ at: new Date().toISOString(), ...event })}\n`);
    };
  }

  // With parallel lanes, lines from several tasks interleave, and an indented
  // "  gate  test  FAIL" no longer belongs to the task printed above it. So
  // every line a task event produces is tagged with the task. One at a time,
  // the output is exactly what it always was.
  let lanes = false;
  let tag: string | undefined;
  const write = (text: string): void => {
    if (!lanes || !tag) return out(text);
    const prefix = `[${tag}] `;
    out(text.replace(/^(?=.)/gm, prefix));
  };

  return (event: RunnerEvent): void => {
    tag = 'taskId' in event && typeof event.taskId === 'string' ? event.taskId : undefined;
    switch (event.type) {
      case 'run_start':
        lanes = (event.parallel ?? 1) > 1;
        write(`${event.total} tasks${event.branch ? ` on branch ${event.branch}` : ''}\n`);
        if (lanes) write(`up to ${event.parallel} at once, each in its own worktree — lines are tagged [task]\n`);
        if (event.workDir) write(`working in ${event.workDir}\n`);
        if (event.runDir) write(`artifacts in ${event.runDir}/\n`);
        write('\n');
        break;

      case 'task_start':
        write(`[${event.index + 1}/${event.total}] ${event.task.id}: ${event.task.title}\n`);
        break;

      case 'setup':
        if (event.ok === undefined) {
          write(`setup [${event.index + 1}/${event.total}] $ ${event.command}\n`);
        } else {
          write(
            `setup    ${event.ok ? 'ok' : `FAILED (exit ${event.exitCode ?? '?'})`}` +
              `${event.durationMs !== undefined ? `  ${seconds(event.durationMs)}` : ''}` +
              `${!event.ok && event.stdoutPath ? `  ${event.stdoutPath}` : ''}\n`,
          );
        }
        break;

      case 'attempt_start':
        if (event.attempt > 1) write(`  retry ${event.attempt}/${event.max}\n`);
        break;

      case 'phase':
        // The line that was missing entirely: between "builder ok" and the
        // first gate result there used to be minutes of silence in which a
        // watcher could not tell work from a hang.
        write(`  · ${PHASE_LABEL[event.phase]}${event.detail ? ` — ${event.detail}` : ''}\n`);
        break;

      case 'command_start':
        // Gate commands print always: "gate project-check FAIL" is useless
        // without the command, and the operator's first move is to run it.
        // Agent command lines are long and only interesting under --verbose.
        if (event.phase === 'gate' || opts.verbose) {
          write(`    $ ${event.command}${event.pid ? `  [pid ${event.pid}]` : ''}\n`);
        }
        break;

      case 'command_end':
        if (opts.verbose && event.stdoutPath) write(`    output ${event.stdoutPath}\n`);
        break;

      case 'tool_event':
        if (opts.verbose) {
          write(`    ${event.tool.name}${event.tool.detail ? `  ${event.tool.detail}` : ''}\n`);
        }
        break;

      case 'output':
        if (opts.verbose) write(indent(event.chunk));
        break;

      case 'agent_done':
        write(
          `  builder  ${event.ok ? 'ok' : 'FAILED'}  ${seconds(event.durationMs)}` +
            `${event.costUsd > 0 ? `  ${usd(event.costUsd)}` : ''}` +
            `${event.toolCalls > 0 ? `  ${event.toolCalls} tool calls` : ''}\n`,
        );
        if (!event.ok && event.error) write(`           ${event.error.split('\n')[0]}\n`);
        // Said once, where it matters: silence from this provider is the CLI's
        // limitation and not evidence that the worker stalled.
        if (!event.toolEventsSupported && opts.verbose) {
          write(`           this provider reports no tool activity — see ${event.stdoutPath ?? 'its stdout artifact'}\n`);
        }
        break;

      case 'gates_done':
        for (const gate of event.results) {
          if (gate.skipped) continue;
          write(
            `  gate     ${gate.name.padEnd(10)} ${gate.ok ? 'pass' : 'FAIL'}  ${seconds(gate.durationMs)}` +
              `${!gate.ok && gate.stdoutPath ? `  ${gate.stdoutPath}` : ''}\n`,
          );
        }
        break;

      case 'worker_committed':
        write(`  ! the worker committed its own work — undone so the gates and reviewer can see it\n`);
        break;

      case 'retrying':
        write(`  cause    ${event.reason}\n`);
        if (event.causedBy) write(`           evidence ${event.causedBy}/\n`);
        break;

      case 'protected_touched':
        write(`  ! touched tests/checks: ${event.files.join(', ')} — flagged for review\n`);
        break;

      // Printed before the review line it belongs to reads "clean", so the
      // absence of a blocker is never mistaken for the absence of a claim.
      case 'claims_discarded':
        write(
          `  ! ${event.findings.length} review finding(s) discarded — git does not support them\n`,
        );
        for (const line of formatDiscarded(event.findings)) write(`           ${line}\n`);
        break;

      case 'agent_note':
        write(`  ! ${event.name}: ${event.note}
`);
        break;

      case 'second_opinion':
        write(`  review   blocking — asking once more before discarding the work\n`);
        break;

      case 'review_done':
        write(
          event.error
            ? `  review   ERROR  ${event.error.slice(0, 120)}${event.rawPath ? `\n           full response ${event.rawPath}` : ''}\n`
            : `  review   ${event.blocking > 0 ? `${event.blocking} blocking` : 'clean'}` +
              ` (${event.findings} finding${event.findings === 1 ? '' : 's'})` +
              `${event.findingsPath ? `  ${event.findingsPath}` : ''}\n`,
        );
        for (const finding of event.details ?? []) {
          write(renderFinding(finding, opts.verbose));
        }
        break;

      case 'task_done':
        if (event.status === 'done') {
          // On a resume this is the only line a finished task prints, so it has
          // to name the task: a column of bare "-> done" tells you nothing.
          write(`  -> ${event.taskId} done${event.commit ? ` ${event.commit.slice(0, 8)}` : ''}\n\n`);
        } else {
          write(`  -> ${event.status.toUpperCase()}: ${event.reason ?? ''}\n`);
          if (event.artifactsDir) write(`     evidence ${event.artifactsDir}/\n`);
          write('\n');
        }
        break;

      case 'plan_revised':
        write(`  plan revised (rev ${event.revision}) after ${event.after} — ${event.total} tasks now\n`);
        if (event.summary) write(`     ${event.summary}\n`);
        for (const change of event.changes) {
          const target = change.into?.length ? `${change.task} -> ${change.into.join(', ')}` : change.task;
          write(`     ${change.kind} ${target}${change.dep ? ` (dep ${change.dep})` : ''}: ${change.why}\n`);
        }
        for (const line of event.warnings) write(`     ${line}\n`);
        write('\n');
        break;

      case 'chain_ancestor_missing':
        write(
          `warning: ancestor run ${event.runId} has no readable state — it counts as $0 toward max_chain_cost_usd\n`,
        );
        break;

      case 'replan_failed':
        write(`  replanning after ${event.after} failed — dependents will be skipped\n`);
        write(`     ${event.error.split('\n')[0]}\n\n`);
        break;

      case 'landed':
        write(
          `  landed   ${event.commit.slice(0, 8)}` +
            (event.over.length > 0
              ? ` — rebased onto ${event.over.join(', ')}${event.gatesRerun ? ', gates re-run on the result' : ''}`
              : ' — fast-forward') +
            '\n',
        );
        break;

      case 'landing_failed':
        write(
          event.kind === 'conflict'
            ? `  ! conflicts with ${event.with.join(', ') || 'work that landed'}` +
                `${event.files && event.files.length > 0 ? ` in ${event.files.join(', ')}` : ''} — retrying from the new tip\n`
            : `  ! gates failed on top of ${event.with.join(', ') || 'work that landed'} — reverted` +
                `${event.revert ? ` (${event.revert.slice(0, 8)})` : ''}, retrying from the new tip\n`,
        );
        break;

      case 'task_restarted':
        write(
          `${event.taskId} was interrupted mid-task — its worktree is discarded and it restarts from the run tip` +
            `${event.parkedBranch ? `\n  its unfinished work is on ${event.parkedBranch}` : ''}\n`,
        );
        break;

      case 'provider_wait':
        write(`provider wait: ${event.provider}: ${event.message} — ${event.waitMs / 1000}s` +
          `${event.retryAt ? `, retry at ${event.retryAt}` : ', wait limit reached at end of wait'}\n`);
        break;
      case 'provider_unavailable':
        write(`${event.reason}\n`);
        break;
      case 'run_end':
        break;
    }
  };
}

/**
 * A finding, at the length the mode allows.
 *
 * Truncating a reviewer's reasoning to one line is how a false blocker becomes
 * unanswerable, so `--verbose` prints it whole and the default says where the
 * whole thing is.
 */
function renderFinding(finding: ReviewFinding, verbose: boolean): string {
  const where = finding.file ? ` ${finding.file}${finding.line ? `:${finding.line}` : ''}` : '';
  const head = `           [${finding.severity}]${where} `;
  if (!verbose) {
    const summary = finding.summary.replace(/\s+/g, ' ');
    return `${head}${summary.length > 100 ? `${summary.slice(0, 100)}…` : summary}\n`;
  }
  const body = [finding.summary, finding.suggestion ? `suggested fix: ${finding.suggestion}` : '']
    .filter(Boolean)
    .join('\n');
  return `${head}\n${indent(body, '             ')}\n`;
}

function indent(text: string, prefix = '    | '): string {
  return text
    .replace(/\s+$/, '')
    .split('\n')
    .map((line) => `${prefix}${line}`)
    .join('\n')
    .concat('\n');
}
