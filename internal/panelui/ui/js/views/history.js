// The History view: every run, newest first -> a run's tasks and attempts ->
// one attempt's artifacts, each in the viewer its kind calls for.
//
//   #/history                                   the run list
//   #/history/<runId>                           one run
//   #/history/<runId>/<taskId>/<attempt>[/<f>]  one attempt, artifact <f> open (ADR 0033, 0035)

import { h, mount } from '../dom.js';
import { badge, kv, table, disclosure, emptyState, errorState, loadingState, notice } from '../components.js';
import { isProblem, outcomeLabel, reviewedOnly, routeSegments } from '../lib/board.js';
import { attemptCitedFiles, attemptEntries, attemptGateResults, attemptRelative, attemptSettlement, artifactKind, runSetupResults } from '../lib/artifacts.js';
import { formatBytes, formatCost, formatDuration, formatElapsed, formatTime, plural, shortSha } from '../lib/format.js';
import { attemptHash, routeHash } from '../lib/routes.js';
import { decisionView, diffView, findingsView, gatesView, markdownView, plainText, toolsView, truncatedNotice } from '../viewers.js';

const OUTCOME = { passed: 'Passed', reviewed: 'Review passed', gate_failed: 'Gates failed', review_failed: 'Review failed', agent_failed: 'Builder failed' };
const OUTCOME_STATUS = { passed: 'done', gate_failed: 'failed', review_failed: 'failed', agent_failed: 'failed' };
const KIND_LABEL = { diff: 'Diff', markdown: 'Report', tools: 'Tool calls', findings: 'Review findings', decision: 'Decision', gate: 'Gate output', text: 'Text' };
const COUNT_ORDER = ['done', 'running', 'blocked', 'skipped', 'pending'];
/** How many times History rereads the journal and the run before it shows a pair that does not agree. */
const SNAPSHOT_ROUNDS = 3;

/** The key History uses for one attempt of one task. */
const attemptKey = (taskId, attempt) => `${taskId}#${Number(attempt)}`;

/** A gate list as comparable text: each gate's name, result and exit code, in name order. */
function gateSummary(gates) {
  return JSON.stringify(
    (Array.isArray(gates) ? gates : [])
      .filter((g) => typeof g?.name === 'string')
      .map((g) => [g.name, g.ok === true, typeof g.exitCode === 'number' ? g.exitCode : null])
      .sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0)),
  );
}

/**
 * Whether a record may be from an execution the journal read does not show,
 * rather than the open execution's own or an earlier one's (ADR 0114, ADR
 * 0117). Either both carry results for the gate group the record's results
 * belong to and they differ, since the runner saves the record with the
 * results it journalled. Or the execution journalled a failed landing gate
 * and the record is not a reverted landing, since after a failed landing gate
 * the runner only records the revert. Or the execution journalled landing
 * results and the record is not a reverted landing: such a record carries no
 * landing results, so it cannot vouch for the journalled ones.
 */
function suspect(record, events, taskId, attempt) {
  const journal = attemptGateResults(events, taskId, attempt);
  const reverted = record?.landing === 'reverted';
  if (!reverted && (journal['landing-gates'] ?? []).length > 0) return true;
  const recorded = Array.isArray(record?.gates) ? record.gates : [];
  const journalled = journal[reverted ? 'landing-gates' : 'gates'] ?? [];
  if (recorded.length === 0 || journalled.length === 0) return false;
  return gateSummary(recorded) !== gateSummary(journalled);
}

/**
 * The attempts for which the run holds a record the journal cannot account
 * for. Each ended execution saved its record first (ADR 0110). `settled`
 * lists those whose latest execution the journal shows ended while the run
 * holds more records than ended executions: the extra record is from an
 * execution that started after the journal was read, and a reread can show
 * it. `unsettled` lists those whose latest execution the journal shows open,
 * with more records than ended executions, and whose latest record is
 * `suspect`: it may be from a later execution, or from an earlier one that
 * saved its record and stopped before journalling its end. A journal reread
 * tells them apart (ADR 0117). An attempt the journal does not show at all
 * is not compared: its record is the only source.
 */
function newerRecords(run, events) {
  const settled = [];
  const unsettled = [];
  for (const t of run?.tasks ?? []) {
    const records = new Map();
    const latest = new Map();
    for (const a of t.record?.attempts ?? []) {
      records.set(Number(a.attempt), (records.get(Number(a.attempt)) ?? 0) + 1);
      latest.set(Number(a.attempt), a);
    }
    for (const [attempt, n] of records) {
      const s = attemptSettlement(events, t.id, attempt);
      if (!s.executed || n <= s.ended) continue;
      if (s.settled) settled.push({ taskId: t.id, attempt });
      else if (suspect(latest.get(attempt), events, t.id, attempt)) unsettled.push({ taskId: t.id, attempt });
    }
  }
  return { settled, unsettled };
}

/**
 * An attempt's files without the landing check logs an earlier execution of
 * the same attempt number left behind. A rerun writes into the same artifact
 * directory, so when the run's journal shows an execution of the attempt and
 * the reconciled results hold no landing results for it, the `landing-gates/`
 * files on disk are not this execution's (ADR 0120). That holds for a stale
 * attempt too: its results come from a record that does not vouch for them.
 * A log the latest execution's own `command_started` cites is kept even so:
 * a runner killed during its landing check journals the start but never the
 * `landing_gates` result, and the log is that execution's (ADR 0144).
 * `journalled` is the events the results were joined from, so a stale
 * attempt, joined from its record alone, cites nothing.
 */
function currentFiles(files, events, journalled, taskId, attempt, results) {
  if ((results['landing-gates'] ?? []).length > 0 || !attemptSettlement(events, taskId, attempt).executed) return files;
  const cited = attemptCitedFiles(journalled, taskId, attempt);
  return (files ?? []).filter((f) => {
    const rel = attemptRelative(f.path);
    return rel.split('/')[0] !== 'landing-gates' || cited.has(rel);
  });
}

/** Whether two journal reads returned the same events: same count, same last one. */
function sameJournal(a, b) {
  if (a.length !== b.length) return false;
  if (a.length === 0) return true;
  const x = a[a.length - 1];
  const y = b[b.length - 1];
  return x.seq === y.seq && JSON.stringify(x.event) === JSON.stringify(y.event);
}

export function render({ api, store, segments, navigate }) {
  const el = h('div', { class: 'view view--history' });
  let seg = segments;
  let ticket = 0;
  const snapshots = new Map();

  const fail = (err, title, actions = []) => {
    if (err.status === 401) return null;
    const next = err.status === 404 ? 'The run directory may have been removed, or the link is from another repository.' : 'Reload the page; if it persists, check that `kalfa panel` is still running.';
    return errorState(title, `${err.message} ${next}`, actions);
  };

  const counts = (c) => h('span', { class: 'counts' }, COUNT_ORDER.filter((s) => c?.[s] > 0).map((s) => badge(s, { label: `${c[s]} ${s}` })));

  function runStatus(entry) {
    const s = entry.state;
    if (!s || isProblem(s)) return 'problem';
    if (s.finishedAt) return s.counts.blocked > 0 ? 'needs-you' : 'finished';
    if (entry.current && store.state.overview?.live) return 'live';
    return 'interrupted';
  }

  async function drawList(my) {
    mount(el, head('History', 'Every run in this repository, newest first.'), loadingState('Loading runs'));
    let res;
    try {
      res = await api.get('/api/runs');
    } catch (err) {
      if (my === ticket) mount(el, head('History'), fail(err, 'Cannot list the runs'));
      return;
    }
    if (my !== ticket) return;
    if (res.runs.length === 0) {
      mount(el, head('History'), emptyState('No runs yet', 'Each run Kalfa makes is kept under .kalfa/runs/ and listed here with its tasks, attempts and evidence. Start one from the Run view.', [h('a', { class: 'btn btn--primary', href: routeHash('run') }, 'Go to the run')]));
      return;
    }
    const rows = res.runs.map((r) => {
      const s = r.state && !isProblem(r.state) ? r.state : null;
      const status = runStatus(r);
      return {
        key: r.runId,
        cells: [
          badge(status, status === 'interrupted' ? { label: 'Unfinished' } : status === 'needs-you' ? { label: 'Has blocks' } : {}),
          h('span', null, h('a', { href: routeHash('history', r.runId) }, r.goal ?? `Run ${r.runId}`), r.current ? h('span', { class: 'muted' }, ' (current)') : null, isProblem(r.state) ? h('span', { class: 'muted' }, ` — state unreadable: ${r.state.problem}`) : null),
          h('span', { class: 'mono' }, r.runId),
          s ? formatTime(s.startedAt, Date.now()) : '—',
          s ? counts(s.counts) : '—',
          s ? formatCost(s.costUsd, { estimated: s.costEstimated, incomplete: s.costIncomplete }) : '—',
          s?.branch ? h('span', { class: 'mono' }, s.branch) : '—',
          s?.parentRunId ? h('a', { class: 'mono', href: routeHash('history', s.parentRunId) }, s.parentRunId) : '—',
        ],
      };
    });
    mount(
      el,
      head('History', `${plural(res.runs.length, 'run')}, newest first. Open one to read its tasks, attempts and evidence.`),
      table([{ label: 'State' }, { label: 'Goal', class: 'task-title' }, { label: 'Run' }, { label: 'Started' }, { label: 'Tasks' }, { label: 'Cost', num: true }, { label: 'Branch' }, { label: 'Follows' }], rows, { caption: 'Runs, newest first' }),
    );
  }

  /**
   * The run's detail and its journal events, for the gate results no file
   * carries (ADR 0048), read as one snapshot: the journal first, then the run.
   * The runner saves an attempt's record before it journals how the attempt
   * ended, so a run read after the journal holds every record the journal's
   * events vouch for (ADR 0104). An execution can also start and save its
   * record between the two reads; the run then holds more records for an
   * attempt than the journal shows ended executions of it while the journal
   * shows the latest one ended, and both are read again
   * until they agree or the journal stops changing (ADR 0110). A journal
   * that cannot be read leaves the attempt record as the only source, and is
   * not kept: the next draw reads both again rather than pair a newer
   * journal with this run. Nor is a pair that never agreed: `stale` names
   * the attempts it disagrees on, which are shown from their record alone
   * (ADR 0114). An open execution with a record it may not have saved is
   * read again too: a reread with no new start of the attempt keeps the
   * journal's results, and one with a new start pairs both again (ADR 0117).
   * Each attempt settles on its own: one confirmed by the last reread keeps
   * its journal results even when another never agrees (ADR 0119).
   */
  function loadSnapshot(runId) {
    if (!snapshots.has(runId)) {
      const readJournal = async () => {
        try {
          const res = await api.get(`/api/journal?runId=${encodeURIComponent(runId)}`);
          return res.events ?? [];
        } catch {
          return null;
        }
      };
      const snapshot = (async () => {
        let journal = await readJournal();
        let run = await api.get(`/api/runs/${encodeURIComponent(runId)}`);
        // Attempts whose journal results may be from another execution than
        // their record: shown from the record alone (ADR 0114, ADR 0117).
        // Each attempt is reconciled on its own, so one that never agrees
        // does not take another's confirmed results with it (ADR 0119).
        let unsure = [];
        for (let round = 0; journal !== null; round += 1) {
          const events = journal.map((e) => e.event);
          const left = newerRecords(run, events);
          if (left.settled.length === 0 && left.unsettled.length === 0) break;
          const again = await readJournal();
          if (again === null) {
            unsure = [...left.settled, ...left.unsettled];
            break;
          }
          // An unchanged journal cannot explain the records: keep the pair as read.
          if (sameJournal(journal, again)) break;
          // Every record of an open attempt was saved before the run read, by
          // an execution that journalled its start before that. If the reread
          // shows no new start of the attempt, the record is the open
          // execution's or an earlier one's, and the journal read with this
          // run stands for that attempt (ADR 0117), whatever other attempts do.
          const later = again.map((e) => e.event);
          const started = ({ taskId, attempt }) => attemptSettlement(later, taskId, attempt).starts !== attemptSettlement(events, taskId, attempt).starts;
          const open = left.unsettled.filter(started);
          if (left.settled.length === 0 && open.length === 0) break;
          if (round === SNAPSHOT_ROUNDS) {
            unsure = [...left.settled, ...open];
            break;
          }
          journal = again;
          run = await api.get(`/api/runs/${encodeURIComponent(runId)}`);
        }
        const events = (journal ?? []).map((e) => e.event);
        const stale = new Set(unsure.map((k) => attemptKey(k.taskId, k.attempt)));
        const keep = journal !== null && stale.size === 0;
        if (!keep && snapshots.get(runId) === snapshot) snapshots.delete(runId);
        return { run, events, stale };
      })();
      snapshots.set(runId, snapshot);
    }
    const pending = snapshots.get(runId);
    return pending.catch((err) => {
      if (snapshots.get(runId) === pending) snapshots.delete(runId);
      throw err;
    });
  }

  /** Plan titles for the current run's tasks (the run detail carries ids only). */
  function titles(runId) {
    const o = store.state.overview;
    const run = o?.run && !isProblem(o.run) ? o.run : null;
    const tasks = run?.runId === runId && o.plan && !isProblem(o.plan) ? o.plan.tasks : [];
    return new Map(tasks.map((t) => [t.id, t.title]));
  }

  const crumbs = (...parts) => h('nav', { class: 'crumbs', 'aria-label': 'Breadcrumb' }, h('ol', null, parts.map((p) => h('li', null, p))));

  async function drawRun(my, runId) {
    mount(el, crumbs(h('a', { href: routeHash('history') }, 'History'), h('span', { class: 'mono', 'aria-current': 'page' }, runId)), loadingState('Loading the run'));
    let run;
    let events;
    try {
      ({ run, events } = await loadSnapshot(runId));
    } catch (err) {
      if (my !== ticket) return;
      mount(el, crumbs(h('a', { href: routeHash('history') }, 'History'), h('span', { class: 'mono' }, runId)), fail(err, err.status === 404 ? 'No such run' : 'Cannot read this run', [h('a', { class: 'btn', href: routeHash('history') }, 'All runs')]));
      return;
    }
    if (my !== ticket) return;
    const state = run.state && !isProblem(run.state) ? run.state : null;
    const names = titles(runId);
    const tasks = run.tasks.map((t) => ({ ...t, status: t.record?.status ?? 'pending' }));
    const segs = routeSegments(tasks);
    const board = tasks.length
      ? table(
          [{ label: 'State', class: 'route' }, { label: 'Task', class: 'task-title' }, { label: 'Attempts' }, { label: 'Cost', num: true }, { label: 'Commit' }],
          tasks.map((t) => {
            const cost = (t.record?.attempts ?? []).reduce((n, a) => n + (a.agentCostUsd ?? 0) + (a.reviewCostUsd ?? 0), 0);
            return {
              key: t.id,
              cells: [
                h('span', { class: 'route-stop' }, badge(t.status), reviewedOnly(t.record) ? h('span', { class: 'reviewed-note' }, reviewedOnly(t.record)) : null),
                h('span', null, h('strong', { class: 'mono' }, t.id), names.get(t.id) ? ` ${names.get(t.id)}` : null, t.record?.reason ? h('span', { class: 'muted block' }, t.record.reason) : null),
                t.attempts.length
                  ? h('span', { class: 'attempt-links' }, t.attempts.map((a) => h('a', { href: attemptHash(runId, t.id, a.attempt), 'aria-label': `${t.id} attempt ${a.attempt}` }, `#${a.attempt}`, a.record ? h('span', { class: 'muted' }, ` ${String(outcomeLabel(a.record, OUTCOME)).toLowerCase()}`) : null)))
                  : h('span', { class: 'muted' }, 'none'),
                t.record?.attempts?.length ? formatCost(cost) : '—',
                t.record?.commit ? h('span', { class: 'mono' }, shortSha(t.record.commit)) : '—',
              ],
            };
          }),
          { class: 'board', caption: 'Tasks in the order the run recorded them' },
        )
      : emptyState('No tasks recorded', 'This run wrote no task state and no attempt evidence. A run stopped before its first task looks like this.');
    if (tasks.length) board.querySelectorAll('tbody td.route').forEach((td, i) => (td.dataset.segment = segs[i]));

    // The worktree setup is a gate group like an attempt's, with its results from the journal.
    const setupFiles = run.files.filter((f) => artifactKind(f.path) === 'gate');
    const setupResults = runSetupResults(events);
    const otherFiles = run.files.filter((f) => artifactKind(f.path) !== 'gate');
    const setup = setupFiles.length || setupResults.length ? h('div', { class: 'section' }, h('h3', null, 'setup/'), gatesView(setupFiles, setupResults, (f) => loadArtifact(runId, f))) : null;
    const runFiles = setup || otherFiles.length
      ? h(
          'section',
          { class: 'section' },
          h('h2', null, 'Run files'),
          h('p', { class: 'muted' }, 'Worktree setup output and plan revisions, which belong to the run rather than to one task.'),
          setup,
          otherFiles.length ? h('div', { class: 'viewer-stack' }, otherFiles.map((f) => lazyFile(runId, f))) : null,
        )
      : null;

    mount(
      el,
      crumbs(h('a', { href: routeHash('history') }, 'History'), h('span', { class: 'mono', 'aria-current': 'page' }, runId)),
      h(
        'header',
        { class: 'view-head' },
        h(
          'div',
          { class: 'view-title' },
          h('h1', null, run.goal ?? `Run ${runId}`),
          state ? counts(Object.fromEntries(COUNT_ORDER.map((s) => [s, tasks.filter((t) => t.status === s).length]))) : null,
          kv(
            [
              ['Run', h('span', { class: 'mono' }, runId)],
              ['Started', state ? formatTime(state.startedAt, Date.now()) : null],
              [state?.finishedAt ? 'Took' : 'Running for', state ? formatElapsed(state.startedAt, Date.now(), state.finishedAt) : null],
              ['Branch', state?.branch ? h('span', { class: 'mono' }, state.branch) : null],
              ['Follows', state?.parentRunId ? h('a', { class: 'mono', href: routeHash('history', state.parentRunId) }, state.parentRunId) : null],
            ],
            { strip: true },
          ),
        ),
      ),
      isProblem(run.state) ? notice(`The run's state file could not be read: ${run.state.problem}. Its evidence is still listed.`, 'error') : null,
      h('section', { class: 'section' }, h('h2', null, 'Tasks'), board),
      runFiles,
    );
  }

  const loadArtifact = (runId, file) => api.get(`/api/runs/${encodeURIComponent(runId)}/artifact?path=${encodeURIComponent(file.path)}`);

  /** A run-level file, opened in place. */
  function lazyFile(runId, file) {
    const host = h('div', { class: 'viewer' });
    const d = disclosure(h('span', null, h('span', { class: 'mono' }, file.path), ' ', h('span', { class: 'muted' }, formatBytes(file.size))), host, false);
    d.addEventListener('toggle', async () => {
      if (!d.open || host.firstChild) return;
      host.append(loadingState('Loading the file'));
      try {
        const body = await loadArtifact(runId, file);
        mount(host, truncatedNotice(body), viewerFor(artifactKind(file.path), body.text));
      } catch (err) {
        mount(host, fail(err, 'Cannot read this file'));
      }
    });
    return d;
  }

  function viewerFor(kind, text, ctx) {
    if (kind === 'diff') return diffView(text);
    if (kind === 'markdown') return markdownView(text);
    if (kind === 'tools') return toolsView(text);
    if (kind === 'findings') return findingsView(text);
    if (kind === 'decision') return decisionView(text, ctx);
    return plainText(text);
  }

  async function drawAttempt(my, runId, taskId, attemptNo, fileId) {
    const top = () => crumbs(h('a', { href: routeHash('history') }, 'History'), h('a', { class: 'mono', href: routeHash('history', runId) }, runId), h('span', { 'aria-current': 'page' }, h('span', { class: 'mono' }, taskId), ` attempt ${attemptNo}`));
    mount(el, top(), loadingState('Loading the attempt'));
    let run;
    let events;
    let stale;
    try {
      ({ run, events, stale } = await loadSnapshot(runId));
    } catch (err) {
      if (my === ticket) mount(el, top(), fail(err, err.status === 404 ? 'No such run' : 'Cannot read this run', [h('a', { class: 'btn', href: routeHash('history') }, 'All runs')]));
      return;
    }
    if (my !== ticket) return;
    const task = run.tasks.find((t) => t.id === taskId);
    const attempt = task?.attempts.find((a) => String(a.attempt) === String(attemptNo));
    if (!task || !attempt) {
      mount(el, top(), emptyState('No such attempt', `Run ${runId} has no attempt ${attemptNo} of task ${taskId}. It may not have started yet, or the link is from another run.`, [h('a', { class: 'btn', href: routeHash('history', runId) }, 'Back to the run')]));
      return;
    }
    const rec = attempt.record;
    const journalled = stale.has(attemptKey(taskId, attempt.attempt)) ? [] : events;
    const results = attemptGateResults(journalled, taskId, attempt.attempt, rec);
    const entries = attemptEntries(currentFiles(attempt.files, events, journalled, taskId, attempt.attempt, results), results);
    const selected = entries.find((e) => e.id === fileId) ?? entries.find((e) => fileId && e.files.some((f) => attemptRelative(f.path) === fileId)) ?? entries[0] ?? null;
    const tabs = h(
      'div',
      { class: 'tabs', role: 'tablist', 'aria-label': `Attempts of ${taskId}` },
      task.attempts.map((a) => h('a', { class: 'tab', role: 'tab', href: attemptHash(runId, taskId, a.attempt), 'aria-selected': String(a.attempt === attempt.attempt) }, `Attempt ${a.attempt}`)),
    );
    const list = entries.length
      ? table(
          [{ label: 'Artifact' }, { label: 'Viewer' }, { label: 'Size', num: true }],
          entries.map((e) => ({
            key: e.id,
            selected: e === selected,
            onSelect: () => navigate(attemptHash(runId, taskId, attempt.attempt, e.id)),
            cells: [h('a', { class: 'mono', href: attemptHash(runId, taskId, attempt.attempt, e.id), 'aria-current': e === selected ? 'true' : null }, e.label), KIND_LABEL[e.kind], formatBytes(e.size)],
          })),
          { class: 'artifact-table', caption: 'Artifacts of this attempt' },
        )
      : emptyState('No artifacts', 'This attempt wrote no evidence files. Runs started with --no-artifacts, and attempts that never reached the builder, look like this.');
    const viewer = h('section', { class: 'section viewer', 'aria-live': 'polite' });
    mount(
      el,
      top(),
      h(
        'header',
        { class: 'view-head' },
        h(
          'div',
          { class: 'view-title' },
          h('h1', null, h('span', { class: 'mono' }, taskId), ` ${titles(runId).get(taskId) ?? ''}`),
          h('div', { class: 'btn-row' }, rec ? badge(OUTCOME_STATUS[rec.outcome] ?? 'pending', { label: outcomeLabel(rec, OUTCOME) }) : badge('pending', { label: 'No result recorded' }), rec?.landing ? badge('needs-you', { label: rec.landing === 'conflict' ? 'Did not land: conflict' : 'Reverted at landing' }) : null, rec?.stoppedBy ? badge('stale', { label: 'Stopped by a cost ceiling' }) : null),
          rec
            ? kv(
                [
                  ['Builder', formatCost(rec.agentCostUsd)],
                  ['Review', formatCost(rec.reviewCostUsd)],
                  ['Time', formatDuration(rec.durationMs)],
                  ['Findings', `${rec.reviewFindings} (${rec.blockingFindings} blocking)`],
                ],
                { strip: true },
              )
            : null,
        ),
      ),
      task.attempts.length > 1 ? tabs : null,
      h('div', { class: 'attempt-work' }, h('div', { class: 'section' }, h('h2', null, 'Artifacts'), list), viewer),
    );
    if (!selected) return;
    const title = h('div', { class: 'section-head' }, h('h2', null, selected.label), h('span', { class: 'muted' }, KIND_LABEL[selected.kind]));
    if (selected.kind === 'gate') {
      // A link to one gate file (an evidence link) opens that stream.
      mount(viewer, title, gatesView(selected.files, results[selected.id] ?? [], (f) => loadArtifact(runId, f), { open: fileId }));
      return;
    }
    mount(viewer, title, loadingState('Loading the artifact'));
    let body;
    try {
      body = await loadArtifact(runId, selected.files[0]);
    } catch (err) {
      if (my === ticket) mount(viewer, title, fail(err, 'Cannot read this artifact'));
      return;
    }
    if (my !== ticket) return;
    const prefix = selected.files[0].path.slice(0, selected.files[0].path.length - selected.id.length);
    const evidenceHref = (p) => {
      const i = p.indexOf(`/runs/${runId}/${prefix}`);
      if (i === -1) return null;
      const rel = p.slice(i + `/runs/${runId}/${prefix}`.length);
      const target = entries.find((e) => e.id === rel || e.files.some((f) => attemptRelative(f.path) === rel));
      // A gate file keeps its own path, so the link opens the stream it cites.
      return target ? attemptHash(runId, taskId, attempt.attempt, target.kind === 'gate' ? rel : target.id) : null;
    };
    mount(viewer, title, truncatedNotice(body), viewerFor(selected.kind, body.text, { evidenceHref }));
  }

  function draw() {
    ticket += 1;
    const my = ticket;
    const [runId, taskId, attemptNo, fileId] = seg;
    // A run page always reads afresh; attempt pages of the same run reuse it.
    if (runId && (!taskId || !attemptNo)) {
      snapshots.delete(runId);
    }
    if (!runId) drawList(my);
    else if (!taskId || !attemptNo) drawRun(my, runId);
    else drawAttempt(my, runId, taskId, attemptNo, fileId);
  }

  draw();
  return {
    el,
    update(next) {
      seg = next;
      draw();
    },
    destroy() {
      ticket += 1;
    },
  };
}

function head(title, text) {
  return h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, title), text ? h('p', { class: 'muted' }, text) : null));
}
