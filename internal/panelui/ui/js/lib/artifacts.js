// Which viewer an artifact file gets, and how an attempt's files group into
// what the History view lists. Pure: no DOM.
//
// Paths are as `GET /api/runs/:runId` lists them, relative to the run
// directory: `artifacts/<task>/<attempt>/<file...>` for attempt evidence,
// `setup/<name>.log` and `plan.rev-<n>.{json,md}` for the run itself. A path
// relative to the attempt directory (`gates/test.stdout.log`) works too.

export const VIEWERS = ['diff', 'markdown', 'tools', 'findings', 'decision', 'gate', 'text'];

const ATTEMPT_PREFIX = /^artifacts\/[^/]+\/\d+\//;

/** The path inside the attempt directory (or the run directory for run-level files). */
export function attemptRelative(path) {
  return String(path ?? '').replace(ATTEMPT_PREFIX, '');
}

/** The viewer for one file: one of VIEWERS. Everything unrecognised is plain text. */
export function artifactKind(path) {
  const rel = attemptRelative(path);
  const parts = rel.split('/');
  const name = parts[parts.length - 1] ?? '';
  if (parts.length > 1 && (parts[0] === 'gates' || parts[0] === 'landing-gates' || parts[0] === 'setup')) return 'gate';
  if (name === 'diff.patch') return 'diff';
  if (/^review(\.second)?\.findings\.json$/.test(name)) return 'findings';
  if (name === 'decision.json') return 'decision';
  if (/\.md$/i.test(name)) return 'markdown';
  if (/\.jsonl$/i.test(name)) return 'tools';
  return 'text';
}

/**
 * `gates/<name>.stdout.log` -> { folder: 'gates', name, stream: 'stdout' },
 * and `gates/<name>/serve.log` -> stream 'serve', the output of the gate's
 * server; null for other files.
 */
export function gateFile(path) {
  const rel = attemptRelative(path);
  const serve = rel.match(/^(gates|landing-gates)\/(.+)\/serve\.log$/);
  if (serve) return { folder: serve[1], name: serve[2], stream: 'serve' };
  const m = rel.match(/^(gates|landing-gates|setup)\/(.+?)(?:\.(stdout|stderr))?\.log$/);
  if (!m) return null;
  return { folder: m[1], name: m[2], stream: m[3] ?? 'stdout' };
}

/** How ArtifactStore names a gate's files (src/state/artifacts.ts `safe`). */
export const safeName = (part) => String(part).replace(/[^A-Za-z0-9._-]/g, '_').replace(/\.{2,}/g, '_') || '_';

const ORDER = ['decision', 'diff', 'findings', 'markdown', 'tools', 'gate', 'text'];

const GATE_FOLDERS = ['gates', 'landing-gates', 'setup'];

/**
 * An attempt's files as entries to list: gate output is folded into one
 * entry per folder (`gates`, `landing-gates`, `setup`); every other file is
 * its own entry. Each entry: `{ id, label, kind, files, size }`, where `id`
 * is the attempt-relative path (or the folder name for a gate group).
 * `results` (from `attemptGateResults`) adds a group for a folder whose
 * gates have results but wrote no files.
 */
export function attemptEntries(files, results = {}) {
  const entries = [];
  const groups = new Map();
  for (const f of files ?? []) {
    const kind = artifactKind(f.path);
    const rel = attemptRelative(f.path);
    if (kind === 'gate') {
      const folder = rel.split('/')[0];
      let g = groups.get(folder);
      if (!g) {
        g = { id: folder, label: `${folder}/`, kind, files: [], size: 0 };
        groups.set(folder, g);
        entries.push(g);
      }
      g.files.push(f);
      g.size += f.size ?? 0;
    } else {
      entries.push({ id: rel, label: rel, kind, files: [f], size: f.size ?? 0 });
    }
  }
  // Gates that printed nothing leave no files; their recorded results still make a group.
  for (const folder of GATE_FOLDERS) {
    if (!groups.has(folder) && (results?.[folder] ?? []).length > 0) entries.push({ id: folder, label: `${folder}/`, kind: 'gate', files: [], size: 0 });
  }
  return entries.sort((a, b) => ORDER.indexOf(a.kind) - ORDER.indexOf(b.kind) || a.label.localeCompare(b.label));
}

/** The strings of a list; empty when it is absent or not a list. */
const strings = (list) => (Array.isArray(list) ? list.filter((s) => typeof s === 'string') : []);

/**
 * Each gate in a folder, joined with what the attempt record says about it:
 * `{ name, ok, exitCode, durationMs, skipped, outputs, skippedOutputs,
 * stdout, stderr, serve }` — `ok` is null when no result is known for that gate,
 * `outputs` / `skippedOutputs` are the paths of the declared outputs that were
 * kept and that a cap kept out, and `stdout` / `stderr` / `serve` (the log of
 * the gate's server) are file entries or null.
 */
export function gateRows(files, recordGates) {
  const rows = new Map();
  const results = new Map((recordGates ?? []).map((g) => [safeName(g.name), g]));
  // A gate that printed nothing (or never ran) has no files: the record still lists it.
  for (const [safe, r] of results) {
    rows.set(safe, { name: r.name, ok: typeof r.ok === 'boolean' ? r.ok : null, exitCode: typeof r.exitCode === 'number' ? r.exitCode : null, durationMs: typeof r.durationMs === 'number' ? r.durationMs : null, skipped: r.skipped === true, outputs: strings(r.outputs), skippedOutputs: strings(r.skippedOutputs), stdout: null, stderr: null, serve: null });
  }
  for (const f of files ?? []) {
    const g = gateFile(f.path);
    if (!g) continue;
    let row = rows.get(g.name);
    if (!row) {
      const r = results.get(g.name);
      row = {
        name: r?.name ?? g.name,
        ok: typeof r?.ok === 'boolean' ? r.ok : null,
        exitCode: typeof r?.exitCode === 'number' ? r.exitCode : null,
        durationMs: typeof r?.durationMs === 'number' ? r.durationMs : null,
        skipped: r?.skipped === true,
        outputs: strings(r?.outputs),
        skippedOutputs: strings(r?.skippedOutputs),
        stdout: null,
        stderr: null,
        serve: null,
      };
      rows.set(g.name, row);
    }
    row[g.stream] = f;
  }
  return [...rows.values()];
}

/** Gate results from `decision.json`'s `gates` list, which carries the same shape as the record. */
export function gatesFromDecision(decision) {
  return namedGateResults(decision?.gates);
}

function namedGateResults(results) {
  return Array.isArray(results) ? results.filter((g) => typeof g?.name === 'string') : [];
}

const setupName = (index) => `setup-${Number(index) + 1}`;

/** A `setup_finished` event as a gate result, named as its files are (`setup-<n>`). */
const setupResult = (e) => ({ name: setupName(e.index), ok: e.ok, exitCode: e.exitCode, durationMs: e.durationMs });

/**
 * Events the runner journals only after it has written the attempt's record:
 * how the attempt ended (ADR 0095). A later attempt starting says the same,
 * and so does `task_blocked` once the builder started: before that (a failed
 * lane setup, a budget stop) a block writes no record.
 */
const SETTLED = new Set(['task_done', 'task_landed', 'task_landed_over_review', 'landing_conflict', 'landing_reverted']);

/**
 * Each gate group's per-gate results for one attempt, keyed by folder
 * (`gates`, `landing-gates`, `setup`), joined from the run's journal events
 * (ADR 0069). Worktree and builder starts bound repeated executions of an
 * attempt number. Setup precedes the builder start, and inherits the attempt
 * from the worktree when it has no paths. The record's more complete results
 * override the journal for the landing rerun on a revert, or the lane
 * otherwise, but only when the record can be the latest execution's: the
 * journal shows no execution of the attempt, or shows the latest one ended
 * (ADR 0095). A record from an earlier execution is not the running one's.
 * A boundary for a lower attempt number before the latest execution ended
 * means the task was restarted (resume starts again at attempt 1) and that
 * execution was interrupted: nothing after it settles it (ADR 0103). So
 * does `task_start` before it ended, and `task_blocked` settles an execution
 * only when its builder started after the task's latest `task_start` (ADR 0111).
 */
export function attemptGateResults(events, taskId, attempt, record) {
  const { out, executed, settled } = walkAttempt(events, taskId, attempt);
  const recorded = namedGateResults(record?.gates);
  if (recorded.length > 0 && (!executed || settled)) {
    const folder = record.landing === 'reverted' ? 'landing-gates' : 'gates';
    out[folder] = recorded;
  }
  return out;
}

/**
 * How the journal shows one attempt's executions ending, by the rules
 * `attemptGateResults` applies: `executed` when it shows any, `settled` when
 * the latest one ended, and `ended`, how many of them ended. The runner saves
 * an execution's record before it journals the end, so the run holds at
 * least `ended` records for the attempt (ADR 0110). `starts` counts the
 * attempt's `task_worktree` and `attempt_start` events: an execution journals
 * one before it saves a record, so a later read with the same count shows
 * no execution the earlier read did not (ADR 0117).
 */
export function attemptSettlement(events, taskId, attempt) {
  const { executed, settled, ended, starts } = walkAttempt(events, taskId, attempt);
  return { executed, settled, ended, starts };
}

/**
 * The attempt-relative paths of the logs the latest execution of one attempt
 * journalled a `command_started` for: the files that execution vouches it
 * wrote, whether or not it lived to journal the command's results. A new
 * execution boundary of the attempt forgets the earlier execution's (ADR 0144).
 * A gate's start vouches for its server's log too, which the event does not
 * name (ADR 0338).
 */
export function attemptCitedFiles(events, taskId, attempt) {
  return walkAttempt(events, taskId, attempt).cited;
}

function walkAttempt(events, taskId, attempt) {
  const n = Number(attempt);
  const out = {};
  const setup = new Map();
  const dir = `/artifacts/${safeName(taskId)}/${n}/setup/`;
  const attemptDir = `/artifacts/${safeName(taskId)}/${n}/`;
  // The logs the latest execution's command starts cite, attempt-relative.
  const cited = new Set();
  let worktreeAttempt;
  let started = false;
  // Whether the journal shows an execution of this attempt, and whether the latest one has ended.
  let executed = false;
  let settled = false;
  // Whether the task restarted before the latest execution ended.
  let abandoned = false;
  // How many executions of this attempt the journal shows ending.
  let ended = 0;
  // How many execution boundaries of this attempt the journal shows.
  let starts = 0;
  for (const e of events ?? []) {
    if (!e || e.taskId !== taskId) continue;
    if (e.type === 'task_start') {
      // A new execution of the task: an execution it finds unended was
      // interrupted, and its builder start does not carry over (ADR 0111).
      if (executed && !settled) abandoned = true;
      started = false;
      continue;
    }
    if (e.type === 'task_worktree') worktreeAttempt = Number(e.attempt);
    if (Number(e.attempt) === n) {
      if (e.type === 'task_worktree' || e.type === 'attempt_start') {
        starts += 1;
        executed = true;
        settled = false;
        abandoned = false;
        delete out.gates;
        delete out['landing-gates'];
        cited.clear();
        // Keep the setup already collected for the first builder start on this cut.
        if (e.type === 'task_worktree' || started) setup.clear();
        started = e.type === 'attempt_start';
      } else if (e.type === 'gates_done' && Array.isArray(e.results)) {
        out.gates = namedGateResults(e.results);
      } else if (e.type === 'landing_gates' && Array.isArray(e.results)) {
        out['landing-gates'] = namedGateResults(e.results);
      } else if (e.type === 'command_started') {
        for (const p of [e.stdoutPath, e.stderrPath]) {
          if (typeof p !== 'string') continue;
          const path = '/' + p.replace(/\\/g, '/');
          const at = path.lastIndexOf(attemptDir);
          if (at < 0) continue;
          const rel = path.slice(at + attemptDir.length);
          cited.add(rel);
          const gate = gateFile(rel);
          if (gate && gate.folder !== 'setup') cited.add(`${gate.folder}/${gate.name}/serve.log`);
        }
      }
    }
    const boundary = e.type === 'task_worktree' || e.type === 'attempt_start';
    const later = boundary && Number(e.attempt) > n;
    if (executed && !settled && boundary && Number(e.attempt) < n) abandoned = true;
    if (executed && !abandoned && (SETTLED.has(e.type) || later || (e.type === 'task_blocked' && started))) {
      if (!settled) ended += 1;
      settled = true;
    }
    if (e.type === 'setup_finished') {
      const paths = [e.stdoutPath, e.stderrPath].filter((p) => typeof p === 'string');
      const matches = paths.length
        ? paths.some((p) => ('/' + p.replace(/\\/g, '/')).includes(dir))
        : worktreeAttempt === n;
      if (matches) setup.set(setupName(e.index), setupResult(e));
    }
  }
  if (setup.size > 0) out.setup = [...setup.values()];
  return { out, executed, settled, ended, starts, cited };
}

/** The run-level setup's results (`setup_finished` events with no task), one per command, the last of each. */
export function runSetupResults(events) {
  const setup = new Map();
  for (const e of events ?? []) {
    if (e && e.type === 'setup_finished' && e.taskId === undefined) setup.set(setupName(e.index), setupResult(e));
  }
  return [...setup.values()];
}
