import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { applyAdrRenumbering, type AdrRenumbering } from '../adr/adr.js';
import { PlanSchema, type Plan, type Task } from '../plan/schema.js';
import { STATE_DIR } from '../state/dir.js';
import { readRunRecord } from '../state/store.js';
import {
  LEDGER_FILE,
  mergeIntoLedger,
  readLedger,
  roundFor,
  writeLedger,
  type LedgerEntry,
} from './ledger.js';

/**
 * `kalfa followup`: carry a run's review findings forward (SPEC W4).
 *
 * With `blocking_severity: blocker`, major findings land silently. This reads
 * the findings of each task's last reviewed attempt, records them in the
 * committed ledger, writes a human-readable list, and writes a plan whose
 * tasks handle them. It calls no agents, runs no git, and spends nothing: it
 * reads `.kalfa/` and writes three files. A human starts the next run.
 *
 * Nothing here creates anything under `.kalfa/`. The helpers that resolve run
 * paths elsewhere make their directories on demand, and a mistyped `--run-id`
 * must not leave an empty run behind.
 */

export const PLAN_FILE = 'kalfa.plan.json';
export const REVIEW_DIR = join('docs', 'review');

const SEVERITIES = ['blocker', 'major', 'minor'] as const;
type Severity = (typeof SEVERITIES)[number];

export interface FollowupOptions {
  cwd: string;
  /** Defaults to the run in `.kalfa/state.json`, else the newest run directory. */
  runId?: string;
  /** Overwrite an existing `kalfa.plan.json`. */
  force?: boolean;
  stateDir?: string;
  write: (text: string) => void;
}

/** One finding as the reviewer stored it, with Kalfa's verdict on it. */
interface StoredFinding {
  severity?: unknown;
  summary?: unknown;
  file?: unknown;
  line?: unknown;
  suggestion?: unknown;
  check?: { status?: unknown } | undefined;
}

/** A run's findings, read from its artifacts and ready for the ledger. */
export interface RunFindings {
  runId: string;
  /** Every task id the run left evidence for. */
  tasks: string[];
  /** Ledger entries without a round, in task then finding order. */
  findings: Array<
    Pick<LedgerEntry, 'id' | 'runId' | 'task' | 'severity' | 'file' | 'line' | 'message' | 'suggestion' | 'status'>
  >;
}

const runsDir = (cwd: string, stateDir: string): string => join(cwd, stateDir, 'runs');

const isDir = (path: string): boolean => {
  try {
    return statSync(path).isDirectory();
  } catch {
    return false;
  }
};

const readJson = (path: string): unknown => {
  try {
    return JSON.parse(readFileSync(path, 'utf8'));
  } catch {
    return undefined;
  }
};

/** The run `followup` acts on when none is named. */
export function defaultRunId(cwd: string, stateDir = STATE_DIR): string | undefined {
  const fromState = readRunRecord(cwd, stateDir)?.runId;
  if (fromState) return fromState;
  const dir = runsDir(cwd, stateDir);
  if (!isDir(dir)) return undefined;
  // Run ids are clock-derived and sort by time.
  return readdirSync(dir)
    .filter((name) => isDir(join(dir, name)))
    .sort()
    .at(-1);
}

/** Attempt numbers with a directory, highest first. */
function attemptsOf(taskDir: string): number[] {
  return readdirSync(taskDir)
    .filter((name) => /^\d+$/.test(name) && isDir(join(taskDir, name)))
    .map(Number)
    .sort((a, b) => b - a);
}

/**
 * The renumber map recorded for a task at or after `fromAttempt`.
 *
 * Findings are written at review, before the attempt lands; the renumbering
 * happens at landing. The journal's `adrs_renumbered` event is the record
 * (ADR 0001), and `decision.json` carries the same map when artifacts are on.
 * Both are read, so either one alone is enough.
 */
export function renumberMapFor(
  cwd: string,
  runId: string,
  taskId: string,
  fromAttempt: number,
  stateDir = STATE_DIR,
): AdrRenumbering[] {
  const pairs: AdrRenumbering[] = [];
  const add = (value: unknown): void => {
    if (!Array.isArray(value)) return;
    for (const pair of value) {
      if (pair && typeof pair.from === 'string' && typeof pair.to === 'string') {
        pairs.push({ from: pair.from, to: pair.to });
      }
    }
  };

  const journal = join(cwd, stateDir, 'journal.jsonl');
  if (existsSync(journal)) {
    for (const line of readFileSync(journal, 'utf8').split('\n')) {
      if (!line.trim()) continue;
      let event: Record<string, unknown>;
      try {
        event = JSON.parse(line) as Record<string, unknown>;
      } catch {
        continue;
      }
      if (event['type'] !== 'adrs_renumbered' || event['runId'] !== runId || event['taskId'] !== taskId) continue;
      const attempt = event['attempt'];
      if (typeof attempt === 'number' && attempt < fromAttempt) continue;
      add(event['renumbered']);
    }
  }

  const taskDir = join(runsDir(cwd, stateDir), runId, 'artifacts', taskId);
  if (isDir(taskDir)) {
    for (const attempt of attemptsOf(taskDir).filter((a) => a >= fromAttempt).reverse()) {
      const decision = readJson(join(taskDir, String(attempt), 'decision.json')) as
        | { adrsRenumbered?: unknown }
        | undefined;
      add(decision?.adrsRenumbered);
    }
  }

  const seen = new Set<string>();
  return pairs.filter((p) => {
    const key = `${p.from}\u0000${p.to}`;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

/**
 * Read the findings of each task's last reviewed attempt.
 *
 * Findings git refuted (`check.status: "unsupported"`) are dropped: the
 * reviewer claimed a change the diff does not contain. The `<n>` in each id
 * is the finding's 1-based position in the stored list, refuted ones
 * included, so ids never shift.
 *
 * Throws, naming the artifact, when a task's latest `review.findings.json`
 * cannot be read, does not parse, or holds no findings list.
 */
export function readRunFindings(cwd: string, runId: string, stateDir = STATE_DIR): RunFindings {
  const artifacts = join(runsDir(cwd, stateDir), runId, 'artifacts');
  const tasks = isDir(artifacts)
    ? readdirSync(artifacts)
        .filter((name) => isDir(join(artifacts, name)))
        .sort()
    : [];

  const findings: RunFindings['findings'] = [];
  for (const task of tasks) {
    const taskDir = join(artifacts, task);
    const attempt = attemptsOf(taskDir).find((a) => existsSync(join(taskDir, String(a), 'review.findings.json')));
    if (attempt === undefined) continue;

    const stored = readReviewFindings(join(taskDir, String(attempt), 'review.findings.json'), stateDir, runId, task, attempt);

    const map = renumberMapFor(cwd, runId, task, attempt, stateDir);
    const rewrite = (text: string): string => (map.length > 0 ? applyAdrRenumbering(text, map) : text);

    (stored.findings as StoredFinding[]).forEach((finding, index) => {
      if (!finding || typeof finding !== 'object') return;
      if (finding.check?.status === 'unsupported') return;
      const severity = SEVERITIES.includes(finding.severity as Severity) ? (finding.severity as Severity) : 'major';
      const file = typeof finding.file === 'string' && finding.file.trim() ? normalizePath(finding.file) : undefined;
      const line = typeof finding.line === 'number' && Number.isInteger(finding.line) ? finding.line : undefined;
      const suggestion =
        typeof finding.suggestion === 'string' && finding.suggestion.trim() ? rewrite(finding.suggestion) : undefined;
      findings.push({
        id: `${runId}:${task}:${index + 1}`,
        runId,
        task,
        severity,
        ...(file ? { file } : {}),
        ...(line !== undefined ? { line } : {}),
        message: rewrite(typeof finding.summary === 'string' ? finding.summary : ''),
        ...(suggestion ? { suggestion } : {}),
        status: 'open',
      });
    });
  }
  return { runId, tasks, findings };
}

/**
 * The task's latest review is the record of what it was told. If it cannot be
 * read, or does not hold a findings list, followup cannot tell "no findings"
 * from "lost findings", so it stops instead of guessing.
 */
function readReviewFindings(
  path: string,
  stateDir: string,
  runId: string,
  task: string,
  attempt: number,
): { findings: unknown[] } {
  const rel = `${stateDir}/runs/${runId}/artifacts/${task}/${attempt}/review.findings.json`;
  let text: string;
  try {
    text = readFileSync(path, 'utf8');
  } catch (err) {
    throw new Error(`cannot read ${rel}: ${(err as Error).message}`);
  }
  let stored: unknown;
  try {
    stored = JSON.parse(text);
  } catch (err) {
    throw new Error(`${rel} is not valid JSON: ${(err as Error).message}`);
  }
  if (!stored || typeof stored !== 'object' || !Array.isArray((stored as { findings?: unknown }).findings)) {
    throw new Error(`${rel} has no "findings" list`);
  }
  return stored as { findings: unknown[] };
}

function normalizePath(path: string): string {
  return path.trim().replace(/\\/g, '/').replace(/^\.\//, '');
}

/** The parent of a run, when the plan it ran (or its state) names one. */
function parentOf(cwd: string, runId: string, stateDir: string): string | undefined {
  let record;
  try {
    record = readRunRecord(cwd, stateDir);
  } catch {
    return undefined;
  }
  if (!record || record.runId !== runId) return undefined;
  const fromState = (record as unknown as Record<string, unknown>)['parentRunId'];
  if (typeof fromState === 'string' && fromState) return fromState;
  const planPath = record.activePlan?.path ?? record.planPath;
  if (!planPath) return undefined;
  const plan = readJson(resolve(cwd, planPath)) as { parentRunId?: unknown } | undefined;
  return typeof plan?.parentRunId === 'string' && plan.parentRunId ? plan.parentRunId : undefined;
}

/** `src/runner/lanes.ts` -> `src/runner`; a root file -> `.`; no file -> `(no file)`. */
export function sourceArea(file: string | undefined): string {
  if (!file) return '(no file)';
  const dirs = normalizePath(file).split('/').slice(0, -1).filter(Boolean);
  return dirs.length === 0 ? '.' : dirs.slice(0, 2).join('/');
}

/** Repository paths a finding's text names: `src/a/b.ts`, `tests/x.test.ts`. */
const PATH_IN_TEXT = /(?<![\w/:.@-])((?:[\w.-]+\/)+[\w.-]*[\w-]\.[A-Za-z0-9]+)(?![\w/])/g;

/** A decision record: cited by findings far more often than edited by their fix. */
const ADR_RECORD = /(?:^|\/)adr\/\d{4}-[^/]+\.md$/i;

function mentionedPaths(text: string): string[] {
  return [...text.matchAll(PATH_IN_TEXT)].map((m) => normalizePath(m[1]!)).filter((p) => !ADR_RECORD.test(p));
}

const STANDING_INSTRUCTIONS = [
  'For every finding listed below:',
  '1. Verify the claim against the code first. A finding can be wrong.',
  '2. If it holds, fix it and add a regression test on the real code path: one that fails before the fix and passes after it, not a test of a helper or a copy of the logic.',
  '3. If it does not hold, reject it with an ADR in docs/adr/ that cites the code showing why.',
  '4. Never weaken or delete an existing assertion.',
  `5. In ${LEDGER_FILE}, set each handled finding's "status" to "fixed" and its "test" to the regression test (file and test name), or set it to "rejected" and its "adr" to the ADR number. Change no other entry.`,
].join('\n');

function findingLine(f: LedgerEntry): string {
  const where = f.file ? ` ${f.file}${f.line !== undefined ? `:${f.line}` : ''}` : '';
  return `- [${f.id}] ${f.severity}${where}: ${f.message}${f.suggestion ? `\n  suggestion: ${f.suggestion}` : ''}`;
}

/**
 * The follow-up plan: one task per top-level source area, in area order,
 * findings without a file last. A task depends on each earlier task that
 * lists one of its files. Returns undefined when there is nothing open.
 */
export function buildFollowupPlan(runId: string, round: number, open: ReadonlyArray<LedgerEntry>): Plan | undefined {
  if (open.length === 0) return undefined;

  const groups = new Map<string, LedgerEntry[]>();
  for (const f of open) {
    const area = sourceArea(f.file);
    groups.set(area, [...(groups.get(area) ?? []), f]);
  }
  const areas = [...groups.keys()].sort((a, b) =>
    a === '(no file)' ? 1 : b === '(no file)' ? -1 : a < b ? -1 : a > b ? 1 : 0,
  );

  const lastWith = new Map<string, string>();
  const tasks: Task[] = areas.map((area, i) => {
    const findings = groups.get(area)!;
    const id = `F${round}.${i + 1}`;
    const files = [
      ...new Set(
        findings.flatMap((f) => [
          ...(f.file ? [f.file] : []),
          ...mentionedPaths(`${f.message}\n${f.suggestion ?? ''}`),
        ]),
      ),
    ].sort();
    const deps = [...new Set(files.flatMap((file) => (lastWith.has(file) ? [lastWith.get(file)!] : [])))];
    for (const file of files) lastWith.set(file, id);

    const label = area === '(no file)' ? 'findings without a file' : area === '.' ? 'the repository root' : area;
    return {
      id,
      title: `Review findings in ${label} (${findings.length})`,
      details: [
        `Follow up ${findings.length} open review finding(s) from run ${runId} (round ${round}) in ${label}. ` +
          `Each is recorded in ${LEDGER_FILE} under its id.`,
        '',
        STANDING_INSTRUCTIONS,
        '',
        'Findings:',
        ...findings.map(findingLine),
      ].join('\n'),
      deps,
      files,
      acceptance: [
        `every finding listed in the details has status "fixed" with a "test", or "rejected" with an "adr", in ${LEDGER_FILE}`,
        'a fixed finding has a regression test on the real code path that fails without the fix',
        'no existing assertion weakened or deleted',
      ],
    };
  });

  return PlanSchema.parse({
    version: 1,
    goal: `Follow up the ${open.length} open review finding(s) of run ${runId} (round ${round}).`,
    parentRunId: runId,
    tasks,
  });
}

function severityCounts(findings: ReadonlyArray<LedgerEntry>): Record<Severity, number> {
  const counts: Record<Severity, number> = { blocker: 0, major: 0, minor: 0 };
  for (const f of findings) counts[f.severity] += 1;
  return counts;
}

const countsLine = (c: Record<Severity, number>): string =>
  `${c.blocker} blocker, ${c.major} major, ${c.minor} minor`;

/** `docs/review/findings-<runId>.md`: the open findings of one run, by task. */
export function renderFindingsDoc(runId: string, round: number, open: ReadonlyArray<LedgerEntry>): string {
  const lines = [
    `# Open review findings: run ${runId}`,
    '',
    `Round ${round}. Written by \`kalfa followup\` from \`${LEDGER_FILE}\`; the ledger is the record, ` +
      `this list is regenerated from it.`,
    '',
  ];
  if (open.length === 0) {
    lines.push('No open findings.', '');
    return lines.join('\n');
  }
  lines.push(`${open.length} open finding(s): ${countsLine(severityCounts(open))}.`, '');
  const byTask = new Map<string, LedgerEntry[]>();
  for (const f of open) byTask.set(f.task, [...(byTask.get(f.task) ?? []), f]);
  for (const [task, findings] of byTask) {
    lines.push(`## ${task}`, '');
    for (const f of findings) {
      const where = f.file ? ` \`${f.file}${f.line !== undefined ? `:${f.line}` : ''}\`` : '';
      lines.push(`- **${f.severity}**${where}: ${f.message} (\`${f.id}\`)`);
      if (f.suggestion) lines.push(`  - suggestion: ${f.suggestion}`);
    }
    lines.push('');
  }
  return lines.join('\n');
}

/** Run `kalfa followup`. Returns the exit code. */
export function followup(opts: FollowupOptions): number {
  const { cwd, write } = opts;
  const stateDir = opts.stateDir ?? STATE_DIR;
  const failWith = (message: string): number => {
    write(`kalfa: ${message}\n`);
    return 1;
  };

  let runId: string | undefined;
  try {
    runId = opts.runId ?? defaultRunId(cwd, stateDir);
  } catch (err) {
    return failWith((err as Error).message);
  }
  if (!runId) return failWith('no run to follow up — nothing has run in this repository');
  if (!isDir(join(runsDir(cwd, stateDir), runId))) {
    return failWith(`no run ${runId}: ${stateDir}/runs/${runId} does not exist`);
  }

  // An unreadable review stops followup before anything is written: treating
  // it as "no findings" would publish an incomplete list and plan.
  let collected: RunFindings;
  try {
    collected = readRunFindings(cwd, runId, stateDir);
  } catch (err) {
    return failWith((err as Error).message);
  }

  // SPEC W4 step 5: an existing plan file is never replaced without --force,
  // and there is no other test. Checked before anything is written, so a
  // refusal leaves the ledger, the findings list and the plan as they were.
  if (!opts.force && existsSync(join(cwd, PLAN_FILE))) {
    return failWith(`${PLAN_FILE} already exists; not overwriting it. Pass --force to replace it.`);
  }

  let ledger;
  try {
    ledger = readLedger(cwd);
  } catch (err) {
    return failWith((err as Error).message);
  }

  const round = roundFor(ledger, runId, parentOf(cwd, runId, stateDir));
  const { ledger: merged, added } = mergeIntoLedger(
    ledger,
    collected.findings.map((f) => ({ ...f, round })),
  );
  const fromRun = merged.findings.filter((f) => f.runId === runId);
  const open = fromRun.filter((f) => f.status === 'open');

  writeLedger(cwd, merged);
  const docPath = join(cwd, REVIEW_DIR, `findings-${runId}.md`);
  mkdirSync(dirname(docPath), { recursive: true });
  writeFileSync(docPath, renderFindingsDoc(runId, round, open), 'utf8');
  const docRel = `docs/review/findings-${runId}.md`;

  const plan = buildFollowupPlan(runId, round, open);
  // `kalfa run` refuses to start fresh over an unfinished run in state.
  let unfinished = false;
  try {
    const record = readRunRecord(cwd, stateDir);
    unfinished = Boolean(record && !record.finishedAt);
  } catch {
    // Unreadable state: `kalfa run` will say so itself.
  }
  const runCommand = unfinished ? 'kalfa run --new' : 'kalfa run';
  if (plan) writeFileSync(join(cwd, PLAN_FILE), `${JSON.stringify(plan, null, 2)}\n`, 'utf8');

  const out: string[] = [
    `run ${runId}, round ${round}: ${fromRun.length} finding(s) in the ledger, ${added.length} new.`,
    `open: ${open.length} (${countsLine(severityCounts(open))})`,
    '',
    `wrote ${LEDGER_FILE}`,
    `wrote ${docRel}`,
  ];
  if (plan) {
    out.push(`wrote ${PLAN_FILE} (parentRunId ${runId}):`);
    for (const task of plan.tasks) {
      out.push(`  ${task.id}: ${task.title}${task.deps.length > 0 ? ` (after ${task.deps.join(', ')})` : ''}`);
    }
    out.push(
      '',
      'next:',
      '  kalfa validate',
      `  git add ${LEDGER_FILE} ${docRel} ${PLAN_FILE}`,
      `  git commit -m "kalfa: follow up review findings of run ${runId}"`,
      `  ${runCommand}`,
    );
  } else {
    out.push(`no open findings: ${PLAN_FILE} left as it is.`, '', 'next:', `  git add ${LEDGER_FILE} ${docRel}`, `  git commit -m "kalfa: review findings of run ${runId}"`);
  }
  write(`${out.join('\n')}\n`);
  return 0;
}
