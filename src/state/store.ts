import { copyFileSync, mkdirSync, renameSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import type { AttemptRecord, ReplanRecord, RunRecord, TaskRecord, TaskStatus } from '../types.js';
import { ensureStateDir } from './dir.js';
import { STATE_SCHEMA_VERSION, readStateFile } from './schema.js';

/**
 * Run state, so a run that dies at 3am can be resumed at 9am without redoing
 * the work that already passed and committed.
 *
 * Written atomically: a half-written state file after a crash would be worse
 * than none, because resume would silently skip tasks.
 */
export class StateStore {
  private readonly path: string;
  private readonly dir: string;
  private record: RunRecord;

  /**
   * @throws StateError when existing state cannot be read, is structurally
   * invalid, or was written by a newer Kalfa. Resuming is the whole point of
   * this file; a reader that shrugs and starts over spends money to redo work
   * that is sitting right there on disk.
   */
  constructor(
    private readonly cwd: string,
    runId: string,
    planPath: string,
    private readonly stateDir = '.kalfa',
    options: { restoreArchived?: boolean } = {},
  ) {
    this.dir = ensureStateDir(cwd, stateDir);
    this.path = join(this.dir, 'state.json');

    const existing = readStateFile(this.path);
    if (existing && existing.record.runId === runId) {
      this.record = existing.record;
      if (existing.migrated) {
        // Keep the original. A migration is code, code has bugs, and the only
        // copy of an interrupted run's provenance is not the place to find out.
        const stamp = new Date().toISOString().replace(/[:.]/g, '-');
        copyFileSync(this.path, `${this.path}.v${existing.diskVersion}.${stamp}.bak`);
        this.flush();
      }
      return;
    }
    const archivePath = join(this.dir, 'runs', runId, 'state.json');
    const archived = options.restoreArchived ? readStateFile(archivePath) : undefined;
    if (archived && archived.record.runId !== runId) {
      throw new Error(`${archivePath} belongs to run ${archived.record.runId}, expected ${runId}`);
    }
    if (existing) {
      // Another run is about to replace the current run's state. Keep its
      // record where its run directory is, so a follow-up chain can still add
      // up what it spent (SPEC W6, ADR 0014).
      const keep = join(this.dir, 'runs', existing.record.runId);
      mkdirSync(keep, { recursive: true });
      copyFileSync(this.path, join(keep, 'state.json'));
    }

    this.record = archived?.record ?? {
      schemaVersion: STATE_SCHEMA_VERSION,
      runId,
      startedAt: new Date().toISOString(),
      planPath,
      tasks: {},
    };
  }

  get run(): RunRecord {
    return this.record;
  }

  private flush(): void {
    // Re-assert the directory: an agent running loose in the repo can delete
    // it, and losing run state mid-run costs more than an extra syscall.
    ensureStateDir(this.cwd, this.stateDir);
    const tmp = `${this.path}.tmp`;
    writeFileSync(tmp, JSON.stringify(this.record, null, 2), 'utf8');
    renameSync(tmp, this.path);
  }

  setRunMeta(
    meta: Partial<
      Pick<
        RunRecord,
        | 'branch'
        | 'baseCommit'
        | 'finishedAt'
        | 'costIncomplete'
        | 'runDir'
        | 'stoppedEarly'
        | 'isolation'
        | 'worktree'
        | 'baseBranch'
        | 'setupCompletedAt'
        | 'costEstimated'
        | 'parallel'
        | 'parentRunId'
      >
    >,
  ): void {
    Object.assign(this.record, meta);
    this.flush();
  }

  /**
   * Clear what marks the run as over, for a resume. A resumed run that kept
   * its old `finishedAt` read as finished to every watcher, so
   * `status --watch` exited at once and left the run going unobserved.
   */
  reopen(): void {
    if (this.record.finishedAt === undefined && this.record.stoppedEarly === undefined) return;
    delete this.record.finishedAt;
    delete this.record.stoppedEarly;
    this.flush();
  }

  task(id: string): TaskRecord {
    let record = this.record.tasks[id];
    if (!record) {
      record = { id, status: 'pending', attempts: [], costUsd: 0, durationMs: 0 };
      this.record.tasks[id] = record;
    }
    return record;
  }

  setStatus(id: string, status: TaskStatus, extra: Partial<TaskRecord> = {}): void {
    const record = this.task(id);
    record.status = status;
    Object.assign(record, extra);
    this.flush();
  }

  /** Drop fields from a task's record, e.g. a worktree that no longer exists. */
  unset(id: string, ...keys: Array<'worktree' | 'blockedBranch' | 'stashRef'>): void {
    const record = this.task(id);
    for (const key of keys) delete record[key];
    this.flush();
  }

  addAttempt(id: string, attempt: AttemptRecord): void {
    const record = this.task(id);
    record.attempts.push(attempt);
    record.costUsd += attempt.agentCostUsd + attempt.reviewCostUsd;
    record.durationMs += attempt.durationMs;
    this.flush();
  }

  /** Spend from a provider call that did not produce a task attempt. */
  addTaskCost(id: string, costUsd: number): void {
    if (costUsd === 0) return;
    this.task(id).costUsd += costUsd;
    this.flush();
  }

  /**
   * Record that the planner was consulted, and — when it produced a plan the
   * run will now follow — which revision a resume must load.
   *
   * One write for both, so a crash between them can never leave a run whose
   * history says "revised" while its resume still loads the old plan.
   */
  addReplan(replan: ReplanRecord, activePlan?: RunRecord['activePlan']): void {
    this.record.replans = [...(this.record.replans ?? []), replan];
    if (activePlan) this.record.activePlan = activePlan;
    this.flush();
  }

  /** Planner consultations so far in this run, failed ones included. */
  replanCount(): number {
    return this.record.replans?.length ?? 0;
  }

  /** A task already finished by an earlier run of the same run id. */
  isDone(id: string): boolean {
    return this.record.tasks[id]?.status === 'done';
  }

  /** Every task's spend plus every mid-run planner consultation's. */
  totalCostUsd(): number {
    const tasks = Object.values(this.record.tasks).reduce((sum, t) => sum + t.costUsd, 0);
    const replans = (this.record.replans ?? []).reduce((sum, r) => sum + r.costUsd, 0);
    return tasks + replans;
  }

  counts(): Record<TaskStatus, number> {
    const counts: Record<TaskStatus, number> = {
      pending: 0,
      running: 0,
      done: 0,
      blocked: 0,
      skipped: 0,
    };
    for (const task of Object.values(this.record.tasks)) counts[task.status] += 1;
    return counts;
  }
}

/**
 * Read the current run record without claiming it.
 *
 * `StateStore` discards state belonging to a different run id, which is right
 * for writing and wrong for reading: `kalfa status` wants to report whatever
 * run last touched this repository, whichever it was.
 *
 * Migration happens in memory only. A reader is not an owner: `kalfa status`
 * must be safe to run against a repository whose run belongs to a newer CLI,
 * and safe means reporting the problem, not rewriting the file.
 *
 * @throws StateError when state exists but cannot be read as this build's
 * shape. Returns undefined only when there is no state at all.
 */
export function readRunRecord(cwd: string, stateDir = '.kalfa'): RunRecord | undefined {
  const path = join(cwd, stateDir, 'state.json');
  return readStateFile(path)?.record;
}

/** Stable, sortable, human-typable run id derived from the clock. */
export function makeRunId(now = new Date()): string {
  const pad = (n: number): string => String(n).padStart(2, '0');
  return (
    `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}` +
    `-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`
  );
}
