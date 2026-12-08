import type { Command } from 'commander';
import { existsSync } from 'node:fs';
import { findConfigPath, loadConfig } from '../config/load.js';
import { applyGc, formatBytes, planGc, type GcOptions, type GcPlan } from '../gc/gc.js';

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
    .option('--keep <n>', 'keep the newest n finished runs', '3')
    .option('--older-than <days>', 'only runs that finished more than this many days ago')
    .option('--artifacts', "also remove each run's .kalfa/runs/<id>/artifacts/")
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
  const keep = parseCount('--keep', opts.keep ?? '3');
  const olderThanDays = opts.olderThan === undefined ? undefined : parseDays(opts.olderThan);
  // Without a kalfa.yaml the default worktree root applies; a kalfa.yaml
  // that does not load fails the command (it may move the root).
  const isolation = existsSync(findConfigPath(cwd)) ? loadConfig(cwd).config.isolation : { dir: null };
  const plan = planGc(cwd, { isolation }, { keep, olderThanDays, artifacts: opts.artifacts ?? false, ...seams });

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
  for (const r of results) write(`${r.runId}  ${r.kind}  ${r.path}  ${r.result}\n`);
}

function describePlan(plan: GcPlan): string {
  if (plan.candidates.length === 0) return 'no finished run to collect\n';
  const lines: string[] = [];
  let total = 0;
  for (const c of plan.candidates) {
    const frees = c.paths.filter((p) => !p.skip).reduce((sum, p) => sum + p.bytes, 0);
    total += frees;
    lines.push(`run ${c.runId} (finished ${c.finishedAt}): would free ${formatBytes(frees)}`);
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
