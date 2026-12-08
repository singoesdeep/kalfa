import { readFileSync, realpathSync, statSync } from 'node:fs';
import { isAbsolute, relative, resolve, sep } from 'node:path';
import { AgentInvoker } from '../agents/provider.js';
import type { AgentConfig, KalfaConfig } from '../config/schema.js';
import {
  configuredPlannerAgent,
  generatePlan,
  PlanGenerationError,
  PlannerUnavailableError,
} from '../plan/generate.js';
import type { Plan } from '../plan/schema.js';
import type { AgentRun } from '../types.js';
import type { Goal } from './schema.js';

/**
 * Non-interactive planning of one queued goal (docs/QUEUE.md, `kalfa auto
 * --queue` step 3). No interview and no answers: whatever the goal leaves
 * open becomes the builder's ADRs. Writes no files and runs no git; the
 * caller commits the plan.
 */

export type GoalPlanOutcome =
  | { kind: 'planned'; plan: Plan; costUsd: number; attempts: number }
  | { kind: 'invalid'; reason: string; costUsd: number }
  | { kind: 'unavailable'; fatal: boolean; reason: string; costUsd: number };

export interface PlanGoalOptions {
  goal: Goal;
  /** The planning worktree: the branch this goal builds on. */
  cwd: string;
  config: KalfaConfig;
  signal?: AbortSignal;
  /** Test seam: builds the planner invoker from the configured agent. */
  makePlanner?: (agent: AgentConfig) => AgentInvoker;
}

/** True when `path` is `root` or lies beneath it. */
export function isInside(root: string, path: string): boolean {
  const rel = relative(root, path);
  return rel === '' || (rel !== '..' && !rel.startsWith(`..${sep}`) && !isAbsolute(rel));
}

/**
 * The goal's spec text for the planner, or the reason the goal fails.
 * Containment is decided on the canonical path the operating system itself
 * resolves (`realpathSync.native`), and the file read is that canonical path,
 * so the file checked is the file read. Node's own `realpathSync` collapses
 * `..` in a link's target lexically, which can approve a different file from
 * the one the kernel opens.
 */
function readGoalSpec(cwd: string, specPath: string): { spec: string } | { invalid: string } {
  const outside = { invalid: `spec ${specPath} is outside the repository` };
  const missing = { invalid: `spec ${specPath} does not exist on the branch this goal builds on` };
  const root = resolve(cwd);
  const target = resolve(root, specPath);
  if (!isInside(root, target)) return outside;

  let real: string;
  try {
    real = realpathSync.native(target);
  } catch {
    return missing;
  }
  // A link inside the worktree, to a file or a directory, may still lead out of it.
  if (!isInside(realpathSync.native(root), real)) return outside;
  if (!statSync(real).isFile()) return missing;

  const contents = readFileSync(real, 'utf8');
  return { spec: `The document is ${specPath} in this repository; read it there as well.\n\n${contents}` };
}

/**
 * The planner with its spend counted, so an outcome that ends in an error
 * still reports what the attempts before it cost. Everything else (provider,
 * label) is the planner's own.
 */
function counting(planner: AgentInvoker): { invoker: AgentInvoker; spent: () => number } {
  let spent = 0;
  const invoker = Object.create(planner) as AgentInvoker;
  invoker.invoke = async (...args: Parameters<AgentInvoker['invoke']>): Promise<AgentRun> => {
    const run = await planner.invoke(...args);
    spent += run.costUsd;
    return run;
  };
  return { invoker, spent: () => spent };
}

export async function planGoal(opts: PlanGoalOptions): Promise<GoalPlanOutcome> {
  let spec: string | undefined;
  if (opts.goal.spec !== undefined) {
    const read = readGoalSpec(opts.cwd, opts.goal.spec);
    if ('invalid' in read) return { kind: 'invalid', reason: read.invalid, costUsd: 0 };
    spec = read.spec;
  }

  const agent = configuredPlannerAgent(opts.config);
  const planner = opts.makePlanner ? opts.makePlanner(agent) : new AgentInvoker(agent, opts.config.pricing);
  const { invoker, spent } = counting(planner);

  try {
    const result = await generatePlan(invoker, {
      goal: opts.goal.goal,
      cwd: opts.cwd,
      answers: [],
      ...(spec !== undefined ? { spec } : {}),
      ...(opts.signal ? { signal: opts.signal } : {}),
    });
    return { kind: 'planned', plan: result.plan, costUsd: result.costUsd, attempts: result.attempts };
  } catch (error) {
    if (error instanceof PlannerUnavailableError) {
      return {
        kind: 'unavailable',
        fatal: error.failure.kind === 'fatal',
        reason: error.message,
        costUsd: spent(),
      };
    }
    if (error instanceof PlanGenerationError) {
      return { kind: 'invalid', reason: error.message, costUsd: spent() };
    }
    throw error;
  }
}
