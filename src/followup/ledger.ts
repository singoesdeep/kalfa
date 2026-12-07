import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { z } from 'zod';
import { citesAdr } from '../adr/adr.js';

/**
 * The committed findings ledger, `kalfa.findings.json` at the repo root.
 *
 * Committed rather than kept under `.kalfa/` so that every worktree a
 * follow-up run creates sees it, and so that a builder handling a finding
 * records the outcome in the same commit as the fix.
 *
 * Entries are keyed by a stable id, `<runId>:<task>:<n>`. `kalfa followup`
 * only ever appends ids it has not seen: an entry already in the ledger is
 * left exactly as it is, because a builder may have set it to `fixed` or
 * `rejected` since. That is what makes re-running `followup` idempotent.
 *
 * A handled finding names its evidence: `test` for a `fixed` one (the test
 * that fails without the fix), `adr` for a `rejected` one (the record, by its
 * four-digit number, that explains why). See ADR 0008.
 */

export const LEDGER_FILE = 'kalfa.findings.json';

export const FindingStatusSchema = z.enum(['open', 'fixed', 'rejected']);
export type FindingStatus = z.infer<typeof FindingStatusSchema>;

export const LedgerEntrySchema = z
  .object({
    id: z.string().min(1),
    round: z.number().int().min(1),
    runId: z.string().min(1),
    task: z.string().min(1),
    /** The reviewed attempt the finding came from (ADR 0081). Absent on entries written before it. */
    attempt: z.number().int().min(1).optional(),
    severity: z.enum(['blocker', 'major', 'minor']),
    file: z.string().optional(),
    line: z.number().int().optional(),
    message: z.string(),
    suggestion: z.string().optional(),
    status: FindingStatusSchema,
    /** The finding blocked an attempt of a task that landed over review. */
    landedOverReview: z.literal(true).optional(),
    /** For `fixed`: the regression test, e.g. `tests/foo.test.ts > rejects x`. */
    test: z.string().optional(),
    /** For `rejected`: the ADR number, e.g. `0007`. */
    adr: z.string().optional(),
    /**
     * The id of the `rejected` entry this finding challenges (SPEC W5): same
     * file, and a line within 15 of it or text citing its ADR. Set once, when
     * the finding is first added.
     */
    reopens: z.string().optional(),
  })
  // Builders edit this file by hand; whatever they add must survive a rewrite.
  .passthrough();

export type LedgerEntry = z.infer<typeof LedgerEntrySchema>;

export const LedgerSchema = z
  .object({
    version: z.literal(1),
    findings: z.array(LedgerEntrySchema).default([]),
  })
  .passthrough();

export type Ledger = z.infer<typeof LedgerSchema>;

export class LedgerError extends Error {
  constructor(
    message: string,
    readonly path: string,
  ) {
    super(message);
    this.name = 'LedgerError';
  }
}

export function ledgerPath(cwd: string): string {
  return join(cwd, LEDGER_FILE);
}

/** The ledger, or an empty one when there is none yet. Throws when it is malformed. */
export function readLedger(cwd: string): Ledger {
  const path = ledgerPath(cwd);
  if (!existsSync(path)) return { version: 1, findings: [] };
  let raw: unknown;
  try {
    raw = JSON.parse(readFileSync(path, 'utf8'));
  } catch (err) {
    throw new LedgerError(`${LEDGER_FILE} is not valid JSON: ${(err as Error).message}`, path);
  }
  const parsed = LedgerSchema.safeParse(raw);
  if (!parsed.success) {
    const issues = parsed.error.issues
      .map((i) => `  ${i.path.length > 0 ? i.path.join('.') : '(root)'}: ${i.message}`)
      .join('\n');
    throw new LedgerError(`${LEDGER_FILE} is not a valid findings ledger:\n${issues}`, path);
  }
  return parsed.data;
}

export function renderLedger(ledger: Ledger): string {
  return `${JSON.stringify(ledger, null, 2)}\n`;
}

export function writeLedger(cwd: string, ledger: Ledger): void {
  writeFileSync(ledgerPath(cwd), renderLedger(ledger), 'utf8');
}

/**
 * Append the entries whose ids the ledger does not have yet, in the order
 * given. Existing entries are never touched. Pure.
 */
export function mergeIntoLedger(
  ledger: Ledger,
  incoming: ReadonlyArray<LedgerEntry>,
): { ledger: Ledger; added: LedgerEntry[] } {
  const known = new Set(ledger.findings.map((f) => f.id));
  const added: LedgerEntry[] = [];
  for (const entry of incoming) {
    if (known.has(entry.id)) continue;
    known.add(entry.id);
    // Parsed for the schema's key order, so the file a first run writes is
    // byte-identical to the one a re-run (which reads it back) writes.
    added.push(LedgerEntrySchema.parse(entry));
  }
  return { ledger: { ...ledger, findings: [...ledger.findings, ...added] }, added };
}

/**
 * Which follow-up round a run's findings belong to.
 *
 * - A run already in the ledger keeps the round it was given, so a re-run
 *   writes the same entries.
 * - Otherwise, a run that follows up a parent in the ledger is one round on.
 * - Otherwise it is round 1.
 */
export function roundFor(ledger: Ledger, runId: string, parentRunId?: string): number {
  const own = ledger.findings.find((f) => f.runId === runId);
  if (own) return own.round;
  if (parentRunId) {
    const parentRounds = ledger.findings.filter((f) => f.runId === parentRunId).map((f) => f.round);
    if (parentRounds.length > 0) return Math.max(...parentRounds) + 1;
  }
  return 1;
}

/** How close, in lines, a finding must be to a rejected one in the same file to reopen it. */
export const REOPEN_LINE_WINDOW = 15;

/**
 * The `rejected` ledger entry a new finding challenges, if any (SPEC W5).
 *
 * Mechanical: the files must be the same, and either both have lines no more
 * than 15 apart, or the finding's text cites the rejected entry's ADR. When
 * several entries qualify, the first in ledger order wins.
 */
export function reopenedEntry(
  ledger: Ledger,
  finding: Pick<LedgerEntry, 'file' | 'line' | 'message' | 'suggestion'>,
): LedgerEntry | undefined {
  if (!finding.file) return undefined;
  const text = `${finding.message}\n${finding.suggestion ?? ''}`;
  return ledger.findings.find((entry) => {
    if (entry.status !== 'rejected' || entry.file !== finding.file) return false;
    const near =
      entry.line !== undefined &&
      finding.line !== undefined &&
      Math.abs(entry.line - finding.line) <= REOPEN_LINE_WINDOW;
    // Recorded as `0007`; `7` or `ADR 0007` by hand mean the same record.
    const adr = entry.adr?.match(/\d+/)?.[0]?.padStart(4, '0');
    const cites = adr !== undefined && citesAdr(text, adr);
    return near || cites;
  });
}
