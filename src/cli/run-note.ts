import type { Plan } from '../plan/schema.js';
import type { RunRecord } from '../types.js';

/**
 * What a fresh run says about the run before it.
 *
 * It used to say "already completed N task(s) ... will redo them" whatever
 * the plan was — including for a brand-new plan with not one task in common,
 * which redoes nothing. Only a task id present in both, and done before, is
 * work this run will redo.
 *
 * `parentRunId` is the run the plan follows up, when it has one. The plan
 * schema does not carry that field yet (W4 adds it), so the caller passes it
 * in rather than this reading it off the plan.
 */
export function freshRunNote(previous: RunRecord, plan: Plan, parentRunId?: string): string {
  const planIds = new Set(plan.tasks.map((t) => t.id));
  const redo = Object.values(previous.tasks)
    .filter((t) => t.status === 'done' && planIds.has(t.id))
    .map((t) => t.id);
  const overlap = Object.keys(previous.tasks).some((id) => planIds.has(id));

  const lines: string[] = [];
  if (parentRunId === previous.runId) {
    lines.push(`note: this plan is a follow-up of run ${previous.runId}. This is a fresh run.`);
  } else if (!overlap) {
    lines.push(
      `note: this is a new plan with no tasks overlapping the previous run ${previous.runId}. ` +
        `This is a fresh run; nothing will be redone.`,
    );
  }
  if (redo.length > 0) {
    lines.push(
      `note: run ${previous.runId} already completed ${redo.length} task(s) that are also in this plan ` +
        `(${redo.join(', ')}). This is a fresh run and will redo them.`,
    );
  } else if (overlap && parentRunId !== previous.runId) {
    lines.push(
      `note: run ${previous.runId} shares task ids with this plan but completed none of them. ` +
        `This is a fresh run; nothing will be redone.`,
    );
  }
  return `${lines.join('\n')}\n\n`;
}
