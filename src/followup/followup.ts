import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, posix, resolve } from 'node:path';
import { applyAdrRenumbering, type AdrRenumbering } from '../adr/adr.js';
import { findConfigPath, loadConfig } from '../config/load.js';
import { DEFAULT_FOLLOWUP_MAX_FINDINGS_PER_TASK, SEVERITY_RANK } from '../config/schema.js';
import { PlanSchema, type Plan, type Task } from '../plan/schema.js';
import { safe } from '../state/artifacts.js';
import { STATE_DIR } from '../state/dir.js';
import { readAncestorState } from '../state/chain.js';
import { readRunRecord } from '../state/store.js';
import {
  LEDGER_FILE,
  mergeIntoLedger,
  readLedger,
  reopenedEntry,
  REOPEN_LINE_WINDOW,
  roundFor,
  writeLedger,
  type Ledger,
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
  /** Checkout that owns the run state and artifacts. Defaults to cwd. */
  stateCwd?: string;
  /** Explicit round when a caller tracks rounds independently of the ledger. */
  round?: number;
  /** Select the open entries to plan. The default is this run's open findings. */
  selectOpen?: (entry: LedgerEntry) => boolean;
  /** `policy.max_followup_rounds`: the last round followup will plan. Default 3. */
  maxFollowupRounds?: number;
  /** `policy.followup_max_findings_per_task`: the target size for area tasks. Default 6. */
  maxFindingsPerTask?: number;
  write: (text: string) => void;
}

export const DEFAULT_MAX_FOLLOWUP_ROUNDS = 3;

/**
 * The repository's follow-up settings. Without a config file, use the
 * defaults. An invalid config throws.
 */
export function followupPolicyFor(
  cwd: string,
  configPath?: string,
): { maxFollowupRounds: number; maxFindingsPerTask: number } {
  const policy = existsSync(findConfigPath(cwd, configPath)) ? loadConfig(cwd, configPath).config.policy : undefined;
  return {
    maxFollowupRounds: policy?.max_followup_rounds ?? DEFAULT_MAX_FOLLOWUP_ROUNDS,
    maxFindingsPerTask: policy?.followup_max_findings_per_task ?? DEFAULT_FOLLOWUP_MAX_FINDINGS_PER_TASK,
  };
}

export function maxFollowupRoundsFor(cwd: string, configPath?: string): number {
  return followupPolicyFor(cwd, configPath).maxFollowupRounds;
}

/** The title of the final plan task that holds reopened findings (SPEC W5). */
export const CHALLENGES_TITLE = 'Challenges to earlier decisions';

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
  findings: Array<Pick<LedgerEntry,
    'id' | 'runId' | 'task' | 'attempt' | 'severity' | 'file' | 'line' | 'message' | 'suggestion' | 'status' |
    'landedOverReview'
  > & { attempt: number }>;
  /**
   * The ADR renumber map each collected attempt's text was rewritten through,
   * by task and then attempt. Only attempts with a non-empty map are present.
   */
  renumbered?: Record<string, Record<number, AdrRenumbering[]>>;
  /**
   * By collected id: the path the collector before F2.5 recorded for a
   * finding whose stored path it misread (`.//src/a.ts` as `/src/a.ts`).
   * Only findings whose two readings differ are present.
   */
  legacyFiles?: Record<string, string>;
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
 * Read each task's latest review, plus earlier blockers if it landed over review.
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
  // The current state matters only when it is this run. When it cannot be
  // read, the run's own archived copy still can; only when neither answers is
  // the current state's error the reason to stop (ADR 0082).
  let current: ReturnType<typeof readRunRecord>;
  let currentError: unknown;
  try {
    current = readRunRecord(cwd, stateDir);
  } catch (err) {
    currentError = err;
  }
  let record = current?.runId === runId ? current : undefined;
  if (!record) {
    record = readAncestorState(cwd, runId, stateDir);
    // An archive is a snapshot. A restored run can go on and land tasks over
    // review after it, and the snapshot would silently drop their earlier
    // blockers (ADR 0092).
    const missed = record ? unrecordedLanding(cwd, record, stateDir) : undefined;
    if (missed) {
      const archive = `${stateDir}/runs/${runId}/state.json`;
      const why = currentError !== undefined ? `${stateDir}/state.json cannot be read (${(currentError as Error).message}) and ` : '';
      throw new Error(
        `${why}${archive} predates the run's own journal: task ${missed.taskId} landed over review after ` +
          `${missed.attempts} attempts, which the archive does not record. Restore ${stateDir}/state.json for run ${runId}.`,
      );
    }
  }
  if (!record && currentError !== undefined) throw currentError;
  const artifactTasks = isDir(artifacts)
    ? readdirSync(artifacts)
        .filter((name) => isDir(join(artifacts, name)))
    : [];
  const landings = new Map(Object.values(record?.tasks ?? {})
    .filter((task) => task.status === 'done' && task.landedOverReview)
    .map((task) => [safe(task.id), task.landedOverReview!]));
  const tasks = [...new Set([...artifactTasks, ...landings.keys()])].sort();

  const findings: RunFindings['findings'] = [];
  // Null prototypes: a task id such as `__proto__` must get its own entry.
  const renumbered: NonNullable<RunFindings['renumbered']> = Object.create(null);
  const legacyFiles: NonNullable<RunFindings['legacyFiles']> = Object.create(null);
  for (const task of tasks) {
    const taskDir = join(artifacts, task);
    const landed = landings.get(task);
    const latest = landed?.attempts ??
      attemptsOf(taskDir).find((a) => existsSync(join(taskDir, String(a), 'review.findings.json')));
    if (latest === undefined) continue;

    const attempts = landed ? Array.from({ length: latest }, (_, index) => index + 1) : [latest];
    for (const attempt of attempts) {
      const stored = readReviewFindings(join(taskDir, String(attempt), 'review.findings.json'), stateDir, runId, task, attempt);
      const map = renumberMapFor(cwd, runId, task, attempt, stateDir);
      if (map.length > 0) (renumbered[task] ??= {})[attempt] = map;
      const rewrite = (text: string): string => (map.length > 0 ? applyAdrRenumbering(text, map) : text);
      (stored.findings as StoredFinding[]).forEach((finding, index) => {
        if (!finding || typeof finding !== 'object') return;
        if (finding.check?.status === 'unsupported') return;
        const severity = SEVERITIES.includes(finding.severity as Severity) ? (finding.severity as Severity) : 'major';
        const blocking = landed && SEVERITY_RANK[severity] >= SEVERITY_RANK[landed.blockingSeverity];
        if (attempt !== latest && !blocking) return;
        const file = typeof finding.file === 'string' && finding.file.trim() ? normalizePath(finding.file) : undefined;
        const line = typeof finding.line === 'number' && Number.isInteger(finding.line) ? finding.line : undefined;
        const suggestion =
          typeof finding.suggestion === 'string' && finding.suggestion.trim() ? rewrite(finding.suggestion) : undefined;
        const position = attempt === latest ? String(index + 1) : `a${attempt}:${index + 1}`;
        const id = `${runId}:${task}:${position}`;
        const legacyFile = typeof finding.file === 'string' ? legacyCollectorPath(finding.file) : undefined;
        if (file && legacyFile && legacyFile !== file) legacyFiles[id] = legacyFile;
        findings.push({
          id,
          runId,
          task,
          attempt,
          severity,
          ...(file ? { file } : {}),
          ...(line !== undefined ? { line } : {}),
          message: rewrite(typeof finding.summary === 'string' ? finding.summary : ''),
          ...(suggestion ? { suggestion } : {}),
          status: 'open',
          ...(blocking ? { landedOverReview: true } : {}),
        });
      });
    }
  }
  return {
    runId,
    tasks,
    findings,
    ...(Object.keys(renumbered).length > 0 ? { renumbered } : {}),
    ...(Object.keys(legacyFiles).length > 0 ? { legacyFiles } : {}),
  };
}

/**
 * A landing over review that the run's journal records and `record` does not.
 *
 * The runner journals `task_landed_over_review` when it stores the landing in
 * state, and a landed task is never run again, so a record without a landing
 * the journal holds is older than the run. Returns the first one found.
 */
function unrecordedLanding(
  cwd: string,
  record: NonNullable<ReturnType<typeof readRunRecord>>,
  stateDir: string,
): { taskId: string; attempts: number } | undefined {
  const journal = join(cwd, stateDir, 'journal.jsonl');
  if (!existsSync(journal)) return undefined;
  for (const line of readFileSync(journal, 'utf8').split('\n')) {
    if (!line.trim()) continue;
    let event: Record<string, unknown>;
    try {
      event = JSON.parse(line) as Record<string, unknown>;
    } catch {
      continue;
    }
    if (event['type'] !== 'task_landed_over_review' || event['runId'] !== record.runId) continue;
    const taskId = event['taskId'];
    if (typeof taskId !== 'string') continue;
    const attempts = typeof event['attempts'] === 'number' ? event['attempts'] : 0;
    const task = record.tasks[taskId];
    const known = task?.status === 'done' ? task.landedOverReview?.attempts : undefined;
    if (known === undefined || known < attempts) return { taskId, attempts };
  }
  return undefined;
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
  // Every leading `./` with the slashes after it: stripping one `./` alone
  // would turn `.//src/a.ts` into the absolute `/src/a.ts`.
  return path.trim().replace(/\\/g, '/').replace(/^(?:\.\/+)+/, '');
}

/**
 * How the collector before F2.5 read a stored path: it stripped a single
 * leading `./`, which turned `.//src/a.ts` into the absolute `/src/a.ts`.
 */
function legacyCollectorPath(path: string): string {
  return path.trim().replace(/\\/g, '/').replace(/^\.\//, '');
}

/**
 * The plan's identity for a repository path (ADR 0075). `posix.normalize`
 * gets the slash-converted path with its leading dot segments intact: stripping
 * one `./` first would turn `.//src/a.ts` into the absolute `/src/a.ts`.
 */
function canonicalPlanPath(path: string): string {
  return posix.normalize(path.trim().replace(/\\/g, '/'));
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
  const dirs = canonicalPlanPath(file).split('/').slice(0, -1).filter(Boolean);
  return dirs.length === 0 ? '.' : dirs.slice(0, 2).join('/');
}

/** Repository paths a finding's text names: `src/a/b.ts`, `tests/x.test.ts`. */
const PATH_IN_TEXT = /(?<![\w/:.@-])((?:[\w.-]+\/)+[\w.-]*[\w-]\.[A-Za-z0-9]+)(?![\w/])/g;

/** A decision record: cited by findings far more often than edited by their fix. */
const ADR_RECORD = /(?:^|\/)adr\/\d{4}-[^/]+\.md$/i;

function mentionedPaths(text: string): string[] {
  return [...text.matchAll(PATH_IN_TEXT)].map((m) => canonicalPlanPath(m[1]!)).filter((p) => !ADR_RECORD.test(p));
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

function splitArea(findings: LedgerEntry[], limit: number): LedgerEntry[][] {
  if (findings.length <= limit) return [findings];

  const byFile = new Map<string, LedgerEntry[]>();
  const fileless: LedgerEntry[][] = [];
  for (const finding of findings) {
    if (!finding.file) {
      fileless.push([finding]);
      continue;
    }
    const file = canonicalPlanPath(finding.file);
    const bucket = byFile.get(file);
    if (bucket) bucket.push(finding);
    else byFile.set(file, [finding]);
  }

  // Fileless findings form their own area and retain ledger order.
  const buckets = [...byFile.keys()].sort().map((file) => byFile.get(file)!).concat(fileless);
  const parts: LedgerEntry[][] = [];
  let part: LedgerEntry[] = [];
  for (const bucket of buckets) {
    if (part.length > 0 && part.length + bucket.length > limit) {
      parts.push(part);
      part = [];
    }
    part = part.concat(bucket);
  }
  parts.push(part);
  return parts;
}

/**
 * The follow-up plan in area order, with large areas split by file and
 * fileless findings after the source areas. A task depends on the latest
 * earlier task listing each of its files. Returns undefined when nothing is open.
 */
export function buildFollowupPlan(
  runId: string,
  round: number,
  open: ReadonlyArray<LedgerEntry>,
  ledger: ReadonlyArray<LedgerEntry> = [],
  maxFindingsPerTask = DEFAULT_FOLLOWUP_MAX_FINDINGS_PER_TASK,
): Plan | undefined {
  if (open.length === 0) return undefined;

  // Reopened findings challenge a decision, not an area: they get their own
  // final task (SPEC W5) and stay out of the area tasks.
  const reopened = open.filter((f) => f.reopens);
  const groups = new Map<string | undefined, LedgerEntry[]>();
  for (const f of open) {
    if (f.reopens) continue;
    const area = f.file ? sourceArea(f.file) : undefined;
    groups.set(area, [...(groups.get(area) ?? []), f]);
  }
  // Default sort puts the undefined fileless key after every directory name.
  const areas = [...groups.keys()].sort();

  const lastWith = new Map<string, string>();
  const filesAndDeps = (id: string, findings: ReadonlyArray<LedgerEntry>): { files: string[]; deps: string[] } => {
    const files = [
      ...new Set(
        findings.flatMap((f) => [
          ...(f.file ? [canonicalPlanPath(f.file)] : []),
          ...mentionedPaths(`${f.message}\n${f.suggestion ?? ''}`),
        ]),
      ),
    ].sort();
    const deps = [...new Set(files.flatMap((file) => (lastWith.has(file) ? [lastWith.get(file)!] : [])))];
    for (const file of files) lastWith.set(file, id);
    return { files, deps };
  };
  const taskParts = areas.flatMap((area) => {
    const parts = splitArea(groups.get(area)!, maxFindingsPerTask);
    const label = area === undefined ? 'findings without a file' : area === '.' ? 'the repository root' : area;
    return parts.map((findings, index) => ({
      findings,
      label,
      part: parts.length > 1 ? `part ${index + 1} of ${parts.length}, ` : '',
    }));
  });
  const tasks: Task[] = taskParts.map(({ findings, label, part }, i) => {
    const id = `F${round}.${i + 1}`;
    const { files, deps } = filesAndDeps(id, findings);

    return {
      id,
      title: `Review findings in ${label} (${part}${findings.length})`,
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

  if (reopened.length > 0) {
    const id = `F${round}.${tasks.length + 1}`;
    const { files, deps } = filesAndDeps(id, reopened);
    const byId = new Map(ledger.map((e) => [e.id, e]));
    const challengeLine = (f: LedgerEntry): string => {
      const earlier = byId.get(f.reopens!);
      const adr = earlier?.adr ? `, rejected with ADR ${earlier.adr}` : '';
      return `${findingLine(f)}\n  reopens: ${f.reopens}${adr}`;
    };
    tasks.push({
      id,
      title: CHALLENGES_TITLE,
      details: [
        `${reopened.length} open review finding(s) from run ${runId} (round ${round}) reopen findings an earlier ` +
          `round rejected with an ADR: each is in the same file as the rejected one, and within ` +
          `${REOPEN_LINE_WINDOW} lines of it or citing its ADR. Each is recorded in ${LEDGER_FILE} under its id, ` +
          `with "reopens" naming the rejected entry.`,
        '',
        'For every finding listed below:',
        '1. Re-examine it against the code and against the ADR that rejected the finding it reopens. Either may be wrong.',
        '2. To reverse the decision: write a new ADR in docs/adr/ that names the record it supersedes, set that ' +
          `record's Status to "superseded by NNNN", fix the code with a regression test on the real code path, and ` +
          `set the finding's "status" to "fixed", its "test" to that test and its "adr" to the new ADR number.`,
        `3. To keep the decision: set the finding's "status" to "rejected" and its "adr" to the ADR that stands.`,
        '4. Never weaken or delete an existing assertion.',
        `5. Change no other entry in ${LEDGER_FILE}.`,
        '',
        'Findings:',
        ...reopened.map(challengeLine),
      ].join('\n'),
      deps,
      files,
      acceptance: [
        `every finding listed in the details has status "fixed" with a "test" and a superseding "adr", or "rejected" with an "adr", in ${LEDGER_FILE}`,
        'a reversed decision has a superseding ADR that names the record it replaces',
        'no existing assertion weakened or deleted',
      ],
    });
  }

  return PlanSchema.parse({
    version: 1,
    goal: `Follow up the ${open.length} open review finding(s) of run ${runId} (round ${round}).`,
    parentRunId: runId,
    tasks,
  });
}

export function severityCounts(findings: ReadonlyArray<LedgerEntry>): Record<Severity, number> {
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

/**
 * What a run cost, or undefined when nothing records it.
 *
 * `.kalfa/state.json` holds the current run, resumes included; an earlier
 * run's total survives only as the `costUsd` of its last `run_end` journal
 * event (cumulative across resumes). See ADR 0011.
 */
export function runCostUsd(cwd: string, runId: string, stateDir = STATE_DIR): number | undefined {
  try {
    const record = readRunRecord(cwd, stateDir);
    if (record && record.runId === runId) {
      return (
        Object.values(record.tasks).reduce((sum, t) => sum + t.costUsd, 0) +
        (record.replans ?? []).reduce((sum, r) => sum + r.costUsd, 0)
      );
    }
  } catch {
    // Unreadable state: fall back to the journal.
  }
  const journal = join(cwd, stateDir, 'journal.jsonl');
  if (!existsSync(journal)) return undefined;
  let cost: number | undefined;
  for (const line of readFileSync(journal, 'utf8').split('\n')) {
    if (!line.trim()) continue;
    let event: Record<string, unknown>;
    try {
      event = JSON.parse(line) as Record<string, unknown>;
    } catch {
      continue;
    }
    if (event['type'] === 'run_end' && event['runId'] === runId && typeof event['costUsd'] === 'number') {
      cost = event['costUsd'];
    }
  }
  return cost;
}

export interface RoundTrend {
  round: number;
  /** Findings recorded for the round, whatever their status now. */
  findings: number;
  /** Total cost of the round's runs; undefined when any run's cost is unknown. */
  costUsd: number | undefined;
}

/**
 * Findings and cost per round, from the ledger. The run being followed up
 * counts in its round even when it left no findings.
 */
export function roundTrend(
  cwd: string,
  stateDir: string,
  ledger: ReadonlyArray<LedgerEntry>,
  current?: { runId: string; round: number },
): RoundTrend[] {
  const rounds = new Map<number, { findings: number; runs: Set<string> }>();
  const slot = (round: number): { findings: number; runs: Set<string> } => {
    let s = rounds.get(round);
    if (!s) rounds.set(round, (s = { findings: 0, runs: new Set() }));
    return s;
  };
  for (const f of ledger) {
    const s = slot(f.round);
    s.findings += 1;
    s.runs.add(f.runId);
  }
  if (current) slot(current.round).runs.add(current.runId);
  return [...rounds.entries()]
    .sort(([a], [b]) => a - b)
    .map(([round, s]) => {
      let costUsd: number | undefined = 0;
      for (const run of [...s.runs].sort()) {
        const cost = runCostUsd(cwd, run, stateDir);
        costUsd = cost === undefined || costUsd === undefined ? undefined : costUsd + cost;
      }
      return { round, findings: s.findings, costUsd };
    });
}

/** `round 1: 45 findings $51.00 · round 2: 22 findings $47.00` */
export function renderTrend(trend: ReadonlyArray<RoundTrend>): string {
  return trend
    .map((t) => `round ${t.round}: ${t.findings} findings ${t.costUsd === undefined ? '$?' : `$${t.costUsd.toFixed(2)}`}`)
    .join(' · ');
}

function trendLine(
  cwd: string,
  stateDir: string,
  ledger: ReadonlyArray<LedgerEntry>,
  runId: string,
  round: number,
): string {
  return `trend: ${renderTrend(roundTrend(cwd, stateDir, ledger, { runId, round }))}`;
}

/**
 * The attempt segment, if any, and the position of `<run>:<task>:<n>` or
 * `<run>:<task>:a<attempt>:<n>`. Parsed after the entry's own run and task,
 * so a task id such as `a2` is never read as an attempt.
 */
function idTail(entry: Pick<LedgerEntry, 'id' | 'runId' | 'task'>): { attempt?: number; position: string } | undefined {
  const prefix = `${entry.runId}:${entry.task}:`;
  if (!entry.id.startsWith(prefix)) return undefined;
  const match = /^(?:a(\d+):)?(\d+)$/.exec(entry.id.slice(prefix.length));
  if (!match) return undefined;
  return { ...(match[1] !== undefined ? { attempt: Number(match[1]) } : {}), position: match[2]! };
}

/**
 * Whether a legacy entry reads as the collected finding: same severity, file,
 * line and message. The message may also match once the attempt's ADR
 * renumber map is applied to the entry, because landing renumbers the records
 * a finding cites after an early follow-up recorded it. Any other difference,
 * a port or a year included, is a different finding (ADR 0101). The entry's
 * file may also be the earlier collector's misreading of the finding's
 * stored path (ADR 0108), but only when `legacyPath` allows it: callers
 * consult that reading only when no finding matches the canonical path
 * (ADR 0113).
 */
function sameFinding(
  entry: LedgerEntry,
  finding: RunFindings['findings'][number],
  collected: Pick<RunFindings, 'renumbered' | 'legacyFiles'>,
  legacyPath: boolean,
): boolean {
  const map = collected.renumbered?.[finding.task]?.[finding.attempt] ?? [];
  const legacyFile = collected.legacyFiles?.[finding.id];
  const sameMessage =
    entry.message === finding.message ||
    (map.length > 0 && applyAdrRenumbering(entry.message, map) === finding.message);
  return (
    entry.severity === finding.severity &&
    ((entry.file === undefined ? undefined : canonicalPlanPath(entry.file)) ===
      (finding.file === undefined ? undefined : canonicalPlanPath(finding.file)) ||
      (legacyPath && legacyFile !== undefined && entry.file === legacyFile)) &&
    entry.line === finding.line &&
    sameMessage
  );
}

/**
 * Give each collected finding the id the ledger already knows it by, or one
 * that cannot collide with an entry from another attempt (ADR 0081).
 *
 * Unqualified ids name positions in the latest reviewed attempt, and the
 * latest attempt moves while a run is unfinished. An entry records the
 * attempt it came from, so a finding whose attempt and position are already
 * in the ledger keeps that entry's id, and a finding whose unqualified id
 * belongs to an entry from another attempt is qualified with its own attempt.
 *
 * An entry with no recorded attempt and no attempt segment predates that
 * rule. Its attempt is the one collected attempt whose finding at its
 * position it reads as. A finding whose id such an entry holds keeps the id
 * only when the entry reads as that finding; otherwise it is qualified and
 * added, so a mismatch keeps both and never drops the collected one (ADR 0091).
 */
function reconcileIds(ledger: Ledger, collected: RunFindings): RunFindings['findings'] {
  const slot = (task: string, attempt: number, position: string): string => [task, attempt, position].join('\u0000');
  const atSlot = new Map<string, Array<RunFindings['findings'][number]>>();
  for (const f of collected.findings) {
    const position = idTail(f)?.position;
    if (position === undefined) continue;
    const key = [f.task, position].join('\u0000');
    atSlot.set(key, [...(atSlot.get(key) ?? []), f]);
  }
  // The earlier collector's path reading identifies a legacy entry's finding
  // only when no finding at its position matches the canonical path (ADR 0113).
  const readsAs = (entry: LedgerEntry, position: string, f: RunFindings['findings'][number]): boolean => {
    if (sameFinding(entry, f, collected, false)) return true;
    if (!sameFinding(entry, f, collected, true)) return false;
    return !(atSlot.get([entry.task, position].join('\u0000')) ?? []).some((g) => sameFinding(entry, g, collected, false));
  };
  const legacyAttempt = (entry: LedgerEntry, position: string): number | undefined => {
    const attempts = new Set((atSlot.get([entry.task, position].join('\u0000')) ?? [])
      .filter((f) => readsAs(entry, position, f))
      .map((f) => f.attempt));
    return attempts.size === 1 ? [...attempts][0] : undefined;
  };
  const attemptOf = (entry: LedgerEntry): number | undefined => {
    if (typeof entry.attempt === 'number') return entry.attempt;
    const tail = idTail(entry);
    if (!tail) return undefined;
    if (tail.attempt !== undefined) return tail.attempt;
    return entry.runId === collected.runId ? legacyAttempt(entry, tail.position) : undefined;
  };
  const byId = new Map<string, LedgerEntry>();
  const bySlot = new Map<string, string>();
  for (const entry of ledger.findings) {
    byId.set(entry.id, entry);
    if (entry.runId !== collected.runId) continue;
    const attempt = attemptOf(entry);
    const position = idTail(entry)?.position;
    if (attempt === undefined || position === undefined) continue;
    const key = slot(entry.task, attempt, position);
    if (!bySlot.has(key)) bySlot.set(key, entry.id);
  }
  return collected.findings.map((f) => {
    const position = idTail(f)?.position;
    if (position === undefined) return f;
    const known = bySlot.get(slot(f.task, f.attempt, position));
    if (known !== undefined) return { ...f, id: known };
    const owner = byId.get(f.id);
    if (!owner || owner.runId !== collected.runId) return f;
    const ownerAttempt = attemptOf(owner);
    // A legacy owner no single attempt claims is this finding only if it
    // matches it on the canonical path: the earlier collector's path reading
    // identifies an owner only when it selects a single attempt (ADR 0116).
    const same = ownerAttempt !== undefined ? ownerAttempt === f.attempt : sameFinding(owner, f, collected, false);
    return same ? f : { ...f, id: `${collected.runId}:${f.task}:a${f.attempt}:${position}` };
  });
}

/** Preview the ledger with the latest findings included, without writing it. */
export function mergeRunFindings(ledger: Ledger, collected: RunFindings, round: number) {
  const reconciled = reconcileIds(ledger, collected);
  // Tag a challenge only when the entry is first added (ADR 0008).
  const merged = mergeIntoLedger(
    ledger,
    reconciled.map((f) => {
      const earlier = reopenedEntry(ledger, f);
      return { ...f, round, ...(earlier ? { reopens: earlier.id } : {}) };
    }),
  );
  // An entry the earlier collector recorded with a misread path keeps it in
  // the append-only ledger; the plan uses the path the artifact names (ADR 0108).
  const existing = new Map(ledger.findings.map((entry) => [entry.id, entry]));
  const planFiles = new Map<string, string>();
  reconciled.forEach((f, index) => {
    const legacy = collected.legacyFiles?.[collected.findings[index]!.id];
    const entry = existing.get(f.id);
    if (legacy !== undefined && f.file !== undefined && entry?.file === legacy) planFiles.set(f.id, f.file);
  });
  return { ...merged, planFiles };
}

/** Run `kalfa followup`. Returns the exit code. */
export function followup(opts: FollowupOptions): number {
  const { cwd, write } = opts;
  const stateCwd = opts.stateCwd ?? cwd;
  const stateDir = opts.stateDir ?? STATE_DIR;
  const failWith = (message: string): number => {
    write(`kalfa: ${message}\n`);
    return 1;
  };

  let runId: string | undefined;
  try {
    runId = opts.runId ?? defaultRunId(stateCwd, stateDir);
  } catch (err) {
    return failWith((err as Error).message);
  }
  if (!runId) return failWith('no run to follow up — nothing has run in this repository');
  if (!isDir(join(runsDir(stateCwd, stateDir), runId))) {
    return failWith(`no run ${runId}: ${stateDir}/runs/${runId} does not exist`);
  }

  // An unreadable review stops followup before anything is written: treating
  // it as "no findings" would publish an incomplete list and plan.
  let collected: RunFindings;
  try {
    collected = readRunFindings(stateCwd, runId, stateDir);
  } catch (err) {
    return failWith((err as Error).message);
  }

  let ledger;
  try {
    ledger = readLedger(cwd);
  } catch (err) {
    return failWith((err as Error).message);
  }

  const round = opts.round ?? roundFor(ledger, runId, parentOf(stateCwd, runId, stateDir));
  const { ledger: merged, added, planFiles } = mergeRunFindings(ledger, collected, round);
  const planEntries = merged.findings.map((f) => (planFiles.has(f.id) ? { ...f, file: planFiles.get(f.id)! } : f));

  // SPEC W5 round cap. Checked before the plan-file test, which a follow-up
  // round nearly always trips (its parent is found through that plan), and
  // not lifted by --force. Nothing is written.
  const maxRounds = opts.maxFollowupRounds ?? DEFAULT_MAX_FOLLOWUP_ROUNDS;
  if (round > maxRounds) {
    const residual = merged.findings.filter((f) => f.status === 'open');
    const lines = [
      `kalfa: run ${runId} is follow-up round ${round}, past policy.max_followup_rounds (${maxRounds}); ` +
        'not planning another round. Nothing was written.',
      '',
      `residual risk: ${residual.length} open finding(s) (${countsLine(severityCounts(residual))})`,
      ...residual.map(findingLine),
      '',
      trendLine(stateCwd, stateDir, merged.findings, runId, round),
    ];
    write(`${lines.join('\n')}\n`);
    return 1;
  }

  // SPEC W4 step 5: an existing plan file is never replaced without --force,
  // and there is no other test. Checked before anything is written, so a
  // refusal leaves the ledger, the findings list and the plan as they were.
  if (!opts.force && existsSync(join(cwd, PLAN_FILE))) {
    return failWith(`${PLAN_FILE} already exists; not overwriting it. Pass --force to replace it.`);
  }

  const fromRun = planEntries.filter((f) => f.runId === runId);
  const open = fromRun.filter((f) => f.status === 'open');

  writeLedger(cwd, merged);
  const docPath = join(cwd, REVIEW_DIR, `findings-${runId}.md`);
  mkdirSync(dirname(docPath), { recursive: true });
  writeFileSync(docPath, renderFindingsDoc(runId, round, open), 'utf8');
  const docRel = `docs/review/findings-${runId}.md`;

  const { selectOpen } = opts;
  const planned = selectOpen
    ? planEntries.filter((f) => f.status === 'open' && selectOpen(f))
    : open;
  const plan = buildFollowupPlan(runId, round, planned, planEntries, opts.maxFindingsPerTask);
  // `kalfa run` refuses to start fresh over an unfinished run in state.
  let unfinished = false;
  try {
    const record = readRunRecord(stateCwd, stateDir);
    unfinished = Boolean(record && !record.finishedAt);
  } catch {
    // Unreadable state: `kalfa run` will say so itself.
  }
  const runCommand = unfinished ? 'kalfa run --new' : 'kalfa run';
  if (plan) writeFileSync(join(cwd, PLAN_FILE), `${JSON.stringify(plan, null, 2)}\n`, 'utf8');

  const out: string[] = [
    `run ${runId}, round ${round}: ${fromRun.length} finding(s) in the ledger, ${added.length} new.`,
    `open: ${open.length} (${countsLine(severityCounts(open))})`,
    trendLine(stateCwd, stateDir, merged.findings, runId, round),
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
