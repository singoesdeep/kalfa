import { posix, win32 } from 'node:path';
import { z } from 'zod';

/** The queue file, at the root of the checkout, committed like the plan. */
export const QUEUE_FILE = 'kalfa.queue.json';

export const GoalStatus = z.enum(['pending', 'running', 'done', 'failed', 'skipped']);
export type GoalStatus = z.infer<typeof GoalStatus>;

/**
 * True for a repository-relative path: not absolute on either platform's
 * rules (a queue file written on Windows is read on Linux and vice versa),
 * with no Windows drive letter (`D:spec.md` is relative to the current
 * directory of drive D, not to the repository), and with no `..` segment
 * under either separator.
 */
export function isRepoRelativePath(path: string): boolean {
  if (posix.isAbsolute(path) || win32.isAbsolute(path)) return false;
  if (/^[A-Za-z]:/.test(path)) return false;
  return !path.split(/[\\/]/).includes('..');
}

export const GoalSchema = z
  .object({
    id: z.string().regex(/^G[1-9][0-9]*$/, 'must be G followed by a number from 1, e.g. G1'),
    goal: z.string().min(1, 'must not be empty'),
    spec: z
      .string()
      .min(1, 'must not be empty')
      .refine(isRepoRelativePath, 'must be a repository-relative path, not absolute and without ".."')
      .optional(),
    status: GoalStatus,
    chainId: z.string().optional(),
    finalBranch: z.string().optional(),
    endReason: z.string().optional(),
    // finite(): JSON text such as 1e309 parses to Infinity, which would be written back as null.
    costUsd: z.number().finite().min(0).optional(),
    startedAt: z.string().optional(),
    finishedAt: z.string().optional(),
    reason: z.string().optional(),
  })
  .strict();
export type Goal = z.infer<typeof GoalSchema>;

export const QueueSchema = z
  .object({
    version: z.literal(1),
    goals: z.array(GoalSchema),
  })
  .strict()
  .superRefine((queue, ctx) => {
    const seen = new Set<string>();
    queue.goals.forEach((goal, i) => {
      if (seen.has(goal.id)) {
        ctx.addIssue({ code: z.ZodIssueCode.custom, path: ['goals', i, 'id'], message: `duplicate goal id ${goal.id}` });
      }
      seen.add(goal.id);
      if (goal.status === 'failed' && !goal.reason) {
        ctx.addIssue({ code: z.ZodIssueCode.custom, path: ['goals', i, 'reason'], message: 'a failed goal needs a reason' });
      }
    });
  });
export type Queue = z.infer<typeof QueueSchema>;
