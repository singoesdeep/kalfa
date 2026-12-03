import { join } from 'node:path';
import type { RunRecord } from '../types.js';
import { readStateFile } from './schema.js';

/**
 * What a run's ancestors spent, for `policy.max_chain_cost_usd` (SPEC W6).
 *
 * A run's chain is the run itself plus every ancestor reached by following
 * `parentRunId`. An ancestor's state is read from the copy kept in its run
 * directory, `.kalfa/runs/<id>/state.json` (ADR 0014), which `StateStore`
 * writes as soon as a new run replaces it in `.kalfa/state.json`. An ancestor whose state is
 * missing or unreadable counts as $0, and the walk stops there: its own parent
 * is unknown.
 */
export interface AncestorCost {
  /** Recorded spend of every ancestor that could be read. */
  costUsd: number;
  /** Ancestors whose state was read, nearest first. */
  found: string[];
  /** Ancestors that were named but could not be read, counted as $0. */
  missing: string[];
}

/** The recorded spend of a run: every task's plus every replan's. */
export function recordCostUsd(record: Pick<RunRecord, 'tasks' | 'replans'>): number {
  return (
    Object.values(record.tasks).reduce((sum, t) => sum + t.costUsd, 0) +
    (record.replans ?? []).reduce((sum, r) => sum + r.costUsd, 0)
  );
}

/** A run's state, or undefined when none can be read. */
export function readAncestorState(cwd: string, runId: string, stateDir = '.kalfa'): RunRecord | undefined {
  try {
    const record = readStateFile(join(cwd, stateDir, 'runs', runId, 'state.json'))?.record;
    return record && record.runId === runId ? record : undefined;
  } catch {
    // Unreadable or too new: counted as missing.
    return undefined;
  }
}

/** Walk `parentRunId` from `parentRunId` upwards, adding up what each ancestor spent. */
export function ancestorCost(cwd: string, parentRunId: string | undefined, stateDir = '.kalfa'): AncestorCost {
  const result: AncestorCost = { costUsd: 0, found: [], missing: [] };
  const seen = new Set<string>();
  let next = parentRunId;
  // The set only guards against a chain that loops back on itself.
  while (next && !seen.has(next)) {
    seen.add(next);
    const record = readAncestorState(cwd, next, stateDir);
    if (!record) {
      result.missing.push(next);
      break;
    }
    result.found.push(next);
    result.costUsd += recordCostUsd(record);
    next = record.parentRunId;
  }
  return result;
}
