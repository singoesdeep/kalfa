import { describe, expect, it } from 'vitest';
import { freshRunNote } from '../src/cli/run-note.js';
import { PlanSchema, type Plan } from '../src/plan/schema.js';
import type { RunRecord, TaskStatus } from '../src/types.js';

/**
 * W7. `kalfa run --new` said the previous run "already completed N task(s)
 * ... will redo them" even when the plan had changed and shared no task.
 */

function previous(tasks: Record<string, TaskStatus>): RunRecord {
  return {
    schemaVersion: 2,
    runId: 'prev-run',
    startedAt: '2026-12-01T10:00:00Z',
    planPath: 'kalfa.plan.json',
    tasks: Object.fromEntries(
      Object.entries(tasks).map(([id, status]) => [id, { id, status, attempts: [], costUsd: 0, durationMs: 0 }]),
    ),
  } as RunRecord;
}

function plan(ids: string[]): Plan {
  return PlanSchema.parse({ version: 1, goal: 'g', tasks: ids.map((id) => ({ id, title: id })) });
}

describe('fresh run note', () => {
  it('says "will redo" only for done tasks whose ids are in the current plan', () => {
    const note = freshRunNote(previous({ T1: 'done', T2: 'done', T3: 'done', T4: 'blocked' }), plan(['T1', 'T2', 'X9']));
    expect(note).toContain('already completed 2 task(s) that are also in this plan (T1, T2)');
    expect(note).toContain('will redo them');
    expect(note).not.toContain('T3');
  });

  it('full overlap counts every done task', () => {
    const note = freshRunNote(previous({ T1: 'done', T2: 'done' }), plan(['T1', 'T2']));
    expect(note).toContain('already completed 2 task(s)');
    expect(note).toContain('will redo them');
  });

  it('a new plan with no overlapping ids says so and names the previous run', () => {
    const note = freshRunNote(previous({ T1: 'done', T2: 'done' }), plan(['K1', 'K2']));
    expect(note).toContain('new plan with no tasks overlapping the previous run prev-run');
    expect(note).not.toContain('will redo');
  });

  it('shared ids that were never completed are not redone', () => {
    const note = freshRunNote(previous({ T1: 'blocked' }), plan(['T1']));
    expect(note).not.toContain('will redo');
    expect(note).toContain('nothing will be redone');
  });

  it('a plan whose parentRunId is the previous run is called a follow-up of it', () => {
    const note = freshRunNote(previous({ T1: 'done' }), plan(['F1', 'F2']), 'prev-run');
    expect(note).toContain('follow-up of run prev-run');
    expect(note).not.toContain('will redo');
    expect(note).not.toContain('new plan');
  });

  it('a parentRunId naming some other run is not a follow-up of this one', () => {
    const note = freshRunNote(previous({ T1: 'done' }), plan(['F1']), 'older-run');
    expect(note).not.toContain('follow-up');
    expect(note).toContain('new plan');
  });
});
