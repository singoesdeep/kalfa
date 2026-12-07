import { InvalidArgumentError, Option, type Command } from 'commander';
import { join } from 'node:path';
import { PROVIDER_UNAVAILABLE_PREFIX } from '../agents/provider-failure.js';
import { interruptedStop, runAutopilot, type EndReason } from '../auto/index.js';
import { loadConfig } from '../config/load.js';
import type { AutopilotConfig } from '../config/schema.js';
import * as git from '../git/git.js';
import { Runner } from '../runner/runner.js';
import { reviewHints, setupWarning, uncommittedChanges, uncommittedWarning } from '../runner/workspace.js';
import { createRenderer } from './render.js';
import { writeRunStart, writeRunTotals } from './run-prose.js';
import { describe } from './watch.js';

const EXIT_CODE: Record<EndReason, number> = {
  converged: 0,
  max_rounds: 0,
  stalled: 0,
  cost: 0,
  followup_failed: 1,
  provider_unavailable: 1,
  run_stopped: 1,
  interrupted: 130,
};

function parseRounds(value: string): number {
  const count = Number(value);
  if (!/^\d+$/.test(value) || !Number.isSafeInteger(count)) {
    throw new InvalidArgumentError('expected a non-negative integer');
  }
  return count;
}

function parseCost(value: string): number {
  const cost = Number(value);
  if (!/^(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(value) || !Number.isFinite(cost)) {
    throw new InvalidArgumentError('expected a finite non-negative USD amount');
  }
  return cost;
}

interface AutoOptions {
  config?: string;
  plan?: string;
  resume?: boolean;
  maxRounds?: number;
  fixSeverity?: AutopilotConfig['fix_severity'];
  maxCost?: number;
  verbose?: boolean;
  jsonl?: boolean;
}

export function addAutoCommand(program: Command): void {
  program.command('auto')
    .description('Run the plan and follow up on review findings until the chain stops')
    .option('-c, --config <path>', 'config file')
    .option('-p, --plan <path>', 'initial plan file (default: kalfa.plan.json)')
    .addOption(new Option('--resume', 'continue the most recent unfinished chain using its saved plan and limits')
      .conflicts(['plan', 'maxRounds', 'fixSeverity', 'maxCost']))
    .option('--max-rounds <n>', 'maximum follow-up rounds after the initial run', parseRounds)
    .addOption(new Option('--fix-severity <blocker|major|minor>', 'lowest finding severity to follow up')
      .choices(['blocker', 'major', 'minor']))
    .option('--max-cost <usd>', 'whole-chain cost ceiling in USD', parseCost)
    .option('-v, --verbose', 'print every command, tool call and gate line as it happens')
    .option('--jsonl', 'emit structured events on stdout and send prose to stderr')
    .action(async (opts: AutoOptions) => {
      const cwd = process.cwd();
      const write = (text: string): void => void (opts.jsonl ? process.stderr : process.stdout).write(text);
      const controller = new AbortController();
      const onSignal = (): void => {
        write('\nstopping autopilot after the current step\n');
        controller.abort();
      };
      process.once('SIGINT', onSignal);
      process.once('SIGTERM', onSignal);
      try {
        const { config } = loadConfig(cwd, opts.config);
        const settings: Partial<AutopilotConfig> = {};
        if (opts.maxRounds !== undefined) settings.max_rounds = opts.maxRounds;
        if (opts.fixSeverity !== undefined) settings.fix_severity = opts.fixSeverity;
        if (opts.maxCost !== undefined) settings.max_cost_usd = opts.maxCost;
        // The same preflight warnings `kalfa run` gives: every round's worktree
        // starts from a commit, so uncommitted edits here never reach the agents.
        if (config.isolation.mode === 'worktree' && git.isRepo(cwd) && git.hasCommits(cwd)) {
          const changes = uncommittedChanges(cwd);
          if (changes.length > 0) write(uncommittedWarning(changes));
        }
        let setupWarned = false;
        const result = await runAutopilot({
          cwd, config, settings, resume: Boolean(opts.resume),
          ...(opts.plan ? { planPath: opts.plan } : {}),
          signal: controller.signal,
          write,
          onEvent: createRenderer({ verbose: Boolean(opts.verbose), jsonl: Boolean(opts.jsonl) }),
          onChainEvent: (event) => {
            if (opts.jsonl) process.stdout.write(`${JSON.stringify(event)}\n`);
            if (event.type === 'auto_end') write(`${describe(event)}\n`);
          },
          onRoundStart: (run, workspace) => {
            const missingSetup = setupWarned ? undefined : setupWarning(config.isolation.setup, workspace.workDir);
            if (missingSetup) {
              setupWarned = true;
              write(missingSetup);
            }
            if (!opts.jsonl) writeRunStart(write, run, workspace);
          },
          run: async (run) => {
            const startedAt = Date.now();
            const summary = await new Runner(run).run();
            writeRunTotals(write, summary, run.store.run, startedAt);
            // With keep: false autopilot removes every clean worktree except an
            // interrupted round's, the last one included when a stop ends the
            // chain; past that point its files are only on the branch.
            const kept = config.isolation.keep || run.signal?.aborted || interruptedStop(summary.stoppedEarly);
            for (const line of reviewHints(run.store.run, { kept: Boolean(kept) })) write(`${line}\n`);
            const inWork = (path: string): string => kept
              ? join(run.workDir ?? cwd, path) : `git show ${run.config.policy.branch}:${path}`;
            if (summary.stoppedEarly && !summary.stoppedEarly.startsWith(PROVIDER_UNAVAILABLE_PREFIX)) {
              write(`stopped early: ${summary.stoppedEarly}\n`);
            }
            if (summary.counts.blocked || summary.counts.skipped || summary.counts.running) {
              write(`read ${inWork('BLOCKED.md')} for what needs you\n`);
            }
            write(`read ${inWork('docs/adr/README.md')} for what it decided instead of asking\n`);
            if (run.artifacts) write(`every attempt's full evidence is in ${run.artifacts.rel(run.artifacts.dir)}/artifacts/\n`);
            return summary;
          },
        });
        process.exitCode = EXIT_CODE[result.reason];
      } catch (err) {
        process.stderr.write(`kalfa: ${err instanceof Error ? err.message : String(err)}\n`);
        process.exitCode = 1;
      } finally {
        process.removeListener('SIGINT', onSignal);
        process.removeListener('SIGTERM', onSignal);
      }
    });
}
