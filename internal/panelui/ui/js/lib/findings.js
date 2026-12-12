// The findings ledger (`kalfa.findings.json`) and a review's findings: filter,
// group and count. Pure: no DOM.

export const SEVERITIES = ['blocker', 'major', 'minor'];
export const STATUSES = ['open', 'fixed', 'rejected'];

/**
 * Narrow ledger entries by status and severity. `'all'`, `''`, null or
 * undefined means no filter on that field. `text` matches id, file, task
 * and message, case-insensitively.
 */
export function filterFindings(entries, filter = {}) {
  const any = (v) => v === undefined || v === null || v === '' || v === 'all';
  const text = String(filter.text ?? '').trim().toLowerCase();
  return (entries ?? []).filter((f) => {
    if (!any(filter.status) && f.status !== filter.status) return false;
    if (!any(filter.severity) && f.severity !== filter.severity) return false;
    if (text) {
      const hay = [f.id, f.file, f.task, f.message, f.summary].filter(Boolean).join(' ').toLowerCase();
      if (!hay.includes(text)) return false;
    }
    return true;
  });
}

/** `{ open: n, fixed: n, rejected: n }` and the same by severity. */
export function countFindings(entries) {
  const byStatus = Object.fromEntries(STATUSES.map((s) => [s, 0]));
  const bySeverity = Object.fromEntries(SEVERITIES.map((s) => [s, 0]));
  for (const f of entries ?? []) {
    if (f.status in byStatus) byStatus[f.status] += 1;
    if (f.severity in bySeverity) bySeverity[f.severity] += 1;
  }
  return { byStatus, bySeverity, total: (entries ?? []).length };
}

/** Findings grouped by severity, most severe first; empty groups left out. Unknown severities come last. */
export function groupBySeverity(findings) {
  const groups = new Map(SEVERITIES.map((s) => [s, []]));
  for (const f of findings ?? []) {
    const s = SEVERITIES.includes(f?.severity) ? f.severity : 'other';
    if (!groups.has(s)) groups.set(s, []);
    groups.get(s).push(f);
  }
  return [...groups.entries()].filter(([, list]) => list.length).map(([severity, list]) => ({ severity, findings: list }));
}

/** `file:line`, `file`, or '' for a finding's location. */
export function findingLocation(f) {
  if (!f?.file) return '';
  return typeof f.line === 'number' ? `${f.file}:${f.line}` : f.file;
}

/** The four-digit ADR number a `rejected` entry names, or null. */
export function adrNumber(value) {
  const m = String(value ?? '').match(/\b(\d{4})\b/);
  return m ? Number(m[1]) : null;
}
