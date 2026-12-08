// The shell's views and the hash grammar (ADR 0033). Pure: no DOM.
//
//   #/<view>                    a view
//   #/<view>/<a>/<b>...         a view with path segments, each URI-encoded
//
// Deep links other views build on:
//   #/commands/job/<jobId>                 a job's console
//   #/history/<runId>/<taskId>/<attempt>   one attempt of one task (P5)
//   #/history/<runId>/<taskId>/<attempt>/<file>   one artifact of it (ADR 0035)
//   #/documents/<root>/<path>              one operator doc (P5)
//   #/findings                             the findings ledger (P5)
//   #/queue                                the goal queue (docs/QUEUE.md Q2)

/** Every view in the navigation, in order. Each has a module at js/views/<id>.js. */
export const VIEWS = [
  { id: 'run', label: 'Run' },
  { id: 'commands', label: 'Commands' },
  { id: 'history', label: 'History' },
  { id: 'queue', label: 'Queue' },
  { id: 'plan', label: 'Plan' },
  { id: 'findings', label: 'Findings' },
  { id: 'documents', label: 'Documents' },
  { id: 'doctor', label: 'Doctor' },
  { id: 'config', label: 'Config' },
];

export const DEFAULT_VIEW = 'run';

/** Parse a location hash into `{ view, segments }`; unknown views fall back to the default. */
export function parseRoute(hash) {
  const raw = String(hash ?? '').replace(/^#\/?/, '');
  const parts = raw === '' ? [] : raw.split('/');
  const decoded = parts.map((p) => {
    try {
      return decodeURIComponent(p);
    } catch {
      return p;
    }
  });
  const [first, ...segments] = decoded;
  if (!first || !VIEWS.some((v) => v.id === first)) return { view: DEFAULT_VIEW, segments: [] };
  return { view: first, segments };
}

/** Build a hash for a view and its segments. */
export function routeHash(view, ...segments) {
  const parts = [view, ...segments.filter((s) => s !== undefined && s !== null && s !== '').map((s) => encodeURIComponent(String(s)))];
  return `#/${parts.join('/')}`;
}

export const jobHash = (jobId) => routeHash('commands', 'job', jobId);
/** An attempt in History; `file` (attempt-relative, e.g. `diff.patch`) opens that artifact (ADR 0035). */
export const attemptHash = (runId, taskId, attempt, file) => routeHash('history', runId, taskId, attempt, file);
export const documentHash = (root, path) => routeHash('documents', root, path);
