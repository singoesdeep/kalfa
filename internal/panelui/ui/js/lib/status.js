// The status model: every state the panel can show, with its text label,
// its icon in /icons.svg and its tone (which colour token family it uses).
// State is never carried by colour alone. Pure: no DOM.

export const STATUS = {
  // Task states (TaskStatus in src/types.ts).
  pending: { label: 'Pending', icon: 'pending', tone: 'neutral' },
  running: { label: 'Running', icon: 'running', tone: 'live' },
  done: { label: 'Done', icon: 'done', tone: 'done' },
  blocked: { label: 'Blocked', icon: 'blocked', tone: 'blocked' },
  skipped: { label: 'Skipped', icon: 'skipped', tone: 'skipped' },
  interrupted: { label: 'Interrupted', icon: 'stale', tone: 'warn' },
  // Run states (the run indicator).
  none: { label: 'No run', icon: 'none', tone: 'neutral' },
  live: { label: 'Live', icon: 'live', tone: 'live' },
  finished: { label: 'Finished', icon: 'finished', tone: 'done' },
  'needs-you': { label: 'Needs you', icon: 'needs-you', tone: 'warn' },
  died: { label: 'Died', icon: 'died', tone: 'blocked' },
  stale: { label: 'Stale', icon: 'stale', tone: 'warn' },
  // Job and check states.
  failed: { label: 'Failed', icon: 'failed', tone: 'blocked' },
  exited: { label: 'Exited', icon: 'done', tone: 'done' },
  cancelled: { label: 'Cancelled', icon: 'skipped', tone: 'skipped' },
  problem: { label: 'Unreadable', icon: 'failed', tone: 'blocked' },
  // Gate results.
  passed: { label: 'Passed', icon: 'done', tone: 'done' },
  // A reviewer's verdict on one criterion (CriterionVerdict in internal/types).
  met: { label: 'Met', icon: 'done', tone: 'done' },
  'not met': { label: 'Not met', icon: 'failed', tone: 'blocked' },
  'cannot tell': { label: 'Cannot tell', icon: 'needs-you', tone: 'warn' },
  // Doctor checks (CheckStatus in src/doctor/doctor.ts).
  ok: { label: 'OK', icon: 'done', tone: 'done' },
  warn: { label: 'Warning', icon: 'needs-you', tone: 'warn' },
  fail: { label: 'Fail', icon: 'failed', tone: 'blocked' },
  skip: { label: 'Skipped', icon: 'skipped', tone: 'skipped' },
  // Findings ledger statuses and review severities.
  open: { label: 'Open', icon: 'needs-you', tone: 'warn' },
  fixed: { label: 'Fixed', icon: 'done', tone: 'done' },
  rejected: { label: 'Rejected', icon: 'skipped', tone: 'skipped' },
  blocker: { label: 'Blocker', icon: 'blocked', tone: 'blocked' },
  major: { label: 'Major', icon: 'needs-you', tone: 'warn' },
  minor: { label: 'Minor', icon: 'pending', tone: 'neutral' },
};

/** Look a status up; anything unknown is shown as itself with a neutral tone, never blank. */
export function statusInfo(status) {
  return STATUS[status] ?? { label: String(status ?? 'Unknown'), icon: 'pending', tone: 'neutral' };
}

/** A finished job's displayed status: exited non-zero is a failure. */
export function jobStatus(job) {
  if (!job) return 'pending';
  if (job.status === 'exited') return job.exitCode === 0 ? 'exited' : 'failed';
  return job.status;
}
