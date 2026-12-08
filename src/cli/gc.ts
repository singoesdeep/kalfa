import type { Command } from 'commander';
import { existsSync } from 'node:fs';
import { findConfigPath, loadConfig } from '../config/load.js';
import { applyGc, formatBytes, gcDefaults, planGc, type GcOptions, type GcPlan } from '../gc/gc.js';

export interface GcCliOptions {
  keep?: string;
  olderThan?: string;
  artifacts?: boolean;
  yes?: boolean;
  json?: boolean;
}

/**
 * `kalfa gc`: list (default) or remove what finished runs left behind.
 * Without `--yes` nothing is deleted.
 */
export function addGcCommand(program: Command): void {
  program
    .command('gc')
    .description('Remove worktrees (and with --artifacts, artifacts) of finished runs; lists only, unless --yes')
    .option('--keep <n>', 'keep the newest n finished runs (default: isolation.gc.keep, else 3)')
    .option('--older-than <days>', 'only runs that finished more than this many days ago (default: isolation.gc.older_than_days)')
    .option('--artifacts', "also remove each run's .kalfa/runs/<id>/artifacts/ (default: isolation.gc.artifacts)")
    .option('--no-artifacts', 'keep artifacts even when isolation.gc.artifacts is true')
    .option('--yes', 'remove; without it gc only lists what it would remove')
    .option('--json', 'print the plan or the results as JSON')
    .action((opts: GcCliOptions) => {
      try {
        runGc(process.cwd(), opts, (text) => process.stdout.write(text));
      } catch (err) {
        process.stderr.write(`kalfa: ${(err as Error).message}\n`);
        process.exitCode = 1;
      }
    });
}

/** The command's body, with its output sink and test seams passed in. */
export function runGc(
  cwd: string,
  opts: GcCliOptions,
  write: (text: string) => void,
  seams: Pick<GcOptions, 'now' | 'isAlive' | 'protectedRunIds'> = {},
): void {
  // Without a kalfa.yaml the default worktree root applies; a kalfa.yaml
  // that does not load fails the command (it may move the root).
  const isolation = existsSync(findConfigPath(cwd)) ? loadConfig(cwd).config.isolation : { dir: null };
  // isolation.gc supplies the defaults; a flag given on the command line wins.
  const defaults = gcDefaults('gc' in isolation ? isolation.gc : undefined);
  const keep = opts.keep !== undefined ? parseCount('--keep', opts.keep) : defaults.keep ?? 3;
  const olderThanDays = opts.olderThan !== undefined ? parseDays(opts.olderThan) : defaults.olderThanDays;
  const artifacts = opts.artifacts ?? defaults.artifacts ?? false;
  const plan = planGc(cwd, { isolation }, { keep, olderThanDays, artifacts, ...seams });

  if (!opts.yes) {
    if (opts.json) {
      write(`${JSON.stringify(plan, null, 2)}\n`);
      return;
    }
    write(describePlan(plan));
    write('nothing deleted; pass --yes to remove\n');
    return;
  }

  const results = applyGc(plan);
  if (opts.json) {
    write(`${JSON.stringify(results, null, 2)}\n`);
    return;
  }
  if (results.length === 0) write('nothing to remove\n');
  for (const r of results) write(`${r.runId ?? `queue ${r.queueId}`}  ${r.kind}  ${r.path}  ${r.result}\n`);
}

function describePlan(plan: GcPlan): string {
  if (plan.candidates.length === 0) return 'no finished run to collect\n';
  const lines: string[] = [];
  let total = 0;
  for (const c of plan.candidates) {
    const frees = c.paths.filter((p) => !p.skip).reduce((sum, p) => sum + p.bytes, 0);
    total += frees;
    const owner = c.runId !== undefined ? `run ${c.runId}` : `queue ${c.queueId} planning worktrees`;
    lines.push(`${owner} (finished ${c.finishedAt}): would free ${formatBytes(frees)}`);
    if (c.paths.length === 0) lines.push('  nothing left on disk');
    for (const p of c.paths) {
      lines.push(`  ${p.kind}  ${p.path}  ${p.skip ? `skipped: ${p.skip}` : formatBytes(p.bytes)}`);
    }
  }
  lines.push(`in all: would free ${formatBytes(total)}`);
  return `${lines.join('\n')}\n`;
}

function parseCount(flag: string, value: string): number {
  if (!/^\d+$/.test(value)) throw new Error(`${flag} ${value}: must be a whole number, 0 or more`);
  return Number(value);
}

function parseDays(value: string): number {
  const n = Number(value);
  if (value.trim() === '' || !Number.isFinite(n) || n < 0) {
    throw new Error(`--older-than ${value}: must be a number of days, 0 or more`);
  }
  return n;
}
