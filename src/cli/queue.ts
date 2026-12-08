import type { Command } from 'commander';
import { realpathSync, statSync } from 'node:fs';
import { resolve } from 'node:path';
import { nextGoalId, readQueue, withQueueLock, writeQueue } from '../queue/file.js';
import { isInside } from '../queue/plan-goal.js';
import { isRepoRelativePath, type Goal, type Queue } from '../queue/schema.js';

/**
 * `kalfa queue add|list|remove|skip`: edits `kalfa.queue.json` in the
 * current directory. None of them call an agent or run git, so they work in
 * any directory, a git checkout or not. The three that edit the queue hold
 * the queue lock from their read to their write, so concurrent edits
 * serialize instead of overwriting each other.
 */
export function addQueueCommand(program: Command): void {
  const queue = program
    .command('queue')
    .description('Manage kalfa.queue.json, the goals the autopilot works through');

  queue
    .command('add')
    .description('Append a pending goal and print its id')
    .argument('<goal>', 'the sentence the planner gets')
    .option('--spec <path>', 'repository path to a document the planner must follow')
    .action((goal: string, opts: { spec?: string }) => {
      guarded(() => {
        const cwd = process.cwd();
        if (opts.spec !== undefined) {
          const problem = specProblem(cwd, opts.spec);
          if (problem) throw new Error(problem);
        }
        const entry = withQueueLock(cwd, () => {
          const current = readQueue(cwd);
          const added: Goal = { id: nextGoalId(current), goal, status: 'pending' };
          if (opts.spec !== undefined) added.spec = opts.spec;
          writeQueue(cwd, { ...current, goals: [...current.goals, added] });
          return added;
        });
        process.stdout.write(`${entry.id}\n`);
      });
    });

  queue
    .command('list')
    .description('Show the queued goals and their status')
    .option('--json', 'print the queue file as JSON')
    .action((opts: { json?: boolean }) => {
      guarded(() => {
        const current = readQueue(process.cwd());
        if (opts.json) {
          process.stdout.write(`${JSON.stringify(current, null, 2)}\n`);
          return;
        }
        if (current.goals.length === 0) {
          process.stdout.write('the queue is empty\n');
          return;
        }
        for (const goal of current.goals) process.stdout.write(`${goalLine(goal)}\n`);
      });
    });

  queue
    .command('remove')
    .description('Remove a pending goal from the queue')
    .argument('<id>', 'goal id, e.g. G1')
    .action((id: string) => {
      guarded(() => {
        const cwd = process.cwd();
        withQueueLock(cwd, () => {
          const current = readQueue(cwd);
          pendingGoal(current, id);
          writeQueue(cwd, { ...current, goals: current.goals.filter((g) => g.id !== id) });
        });
        process.stdout.write(`removed ${id}\n`);
      });
    });

  queue
    .command('skip')
    .description('Mark a pending goal skipped')
    .argument('<id>', 'goal id, e.g. G1')
    .action((id: string) => {
      guarded(() => {
        const cwd = process.cwd();
        withQueueLock(cwd, () => {
          const current = readQueue(cwd);
          pendingGoal(current, id);
          writeQueue(cwd, {
            ...current,
            goals: current.goals.map((g) => (g.id === id ? { ...g, status: 'skipped' } : g)),
          });
        });
        process.stdout.write(`skipped ${id}\n`);
      });
    });
}

/** Runs a subcommand body; any error becomes `kalfa: <message>` and exit code 1. */
function guarded(body: () => void): void {
  try {
    body();
  } catch (err) {
    process.stderr.write(`kalfa: ${(err as Error).message}\n`);
    process.exitCode = 1;
  }
}

/** The goal with this id, refused unless it is pending (the same refusal for remove and skip). */
function pendingGoal(queue: Queue, id: string): Goal {
  const goal = queue.goals.find((g) => g.id === id);
  if (!goal) throw new Error(`no goal ${id} in the queue`);
  if (goal.status !== 'pending') throw new Error(`goal ${id} is ${goal.status}; only a pending goal can be removed`);
  return goal;
}

/**
 * Why `--spec <path>` is refused, or undefined when it names a file in the
 * checkout. A link inside the checkout that leads out of it is refused, by
 * comparing real paths, as the queue's planner does (ADR 0127).
 */
function specProblem(cwd: string, spec: string): string | undefined {
  if (spec.length === 0 || !isRepoRelativePath(spec)) {
    return `--spec ${spec}: must be a repository-relative path, not absolute, without a drive letter and without ".."`;
  }
  const target = resolve(cwd, spec);
  let isFile = false;
  try {
    isFile = statSync(target).isFile();
  } catch {
    isFile = false;
  }
  if (!isFile) return `--spec ${spec}: no such file in ${cwd}`;
  if (!isInside(realpathSync.native(cwd), realpathSync.native(target))) {
    return `--spec ${spec}: leads outside the checkout ${cwd}`;
  }
  return undefined;
}

/**
 * One goal on one line. Line breaks and other control characters in its text
 * fields are written as escapes (`\n`, `\r`, `\t`, `\u2028`, ...);
 * `--json` keeps the original values.
 */
function goalLine(goal: Goal): string {
  const parts = [goal.id, goal.status, oneLine(goal.goal)];
  if (goal.spec !== undefined) parts.push(`[spec: ${oneLine(goal.spec)}]`);
  if (goal.chainId !== undefined) parts.push(`chain ${oneLine(goal.chainId)}`);
  if (goal.finalBranch !== undefined) parts.push(`branch ${oneLine(goal.finalBranch)}`);
  if (goal.costUsd !== undefined) parts.push(`$${goal.costUsd.toFixed(2)}`);
  return parts.join('  ');
}

const ESCAPES: Record<string, string> = { '\n': '\\n', '\r': '\\r', '\t': '\\t' };

/** `text` with every control character and Unicode line or paragraph separator escaped. */
function oneLine(text: string): string {
  return text.replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/g, (ch) =>
    ESCAPES[ch] ?? `\\u${ch.charCodeAt(0).toString(16).padStart(4, '0')}`);
}
