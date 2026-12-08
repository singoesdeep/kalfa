import { InvalidArgumentError, Option, type Command } from 'commander';
import { existsSync } from 'node:fs';
import { join } from 'node:path';
import { PROVIDER_UNAVAILABLE_PREFIX } from '../agents/provider-failure.js';
import { runAutopilot, type AutopilotOptions, type EndReason } from '../auto/index.js';
import { loadConfig } from '../config/load.js';
import type { AutopilotConfig } from '../config/schema.js';
import * as git from '../git/git.js';
import { runQueue, type QueueSummary } from '../queue/engine.js';
import { Runner, type RunnerOptions, type RunSummary } from '../runner/runner.js';
import { reviewHints, setupWarning, uncommittedChanges, uncommittedWarning, type Workspace } from '../runner/workspace.js';
import type { JournalEvent } from '../journal/journal.js';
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

function parsePositive(value: string): number {
  const count = Number(value);
  if (!/^\d+$/.test(value) || !Number.isSafeInteger(count) || count < 1) {
    throw new InvalidArgumentError('expected a positive integer');
  }
  return count;
}

const QUEUE_EXIT_CODE: Record<QueueSummary['reason'], number> = {
  no_pending: 0,
  max_goals: 0,
  cost: 0,
  provider_unavailable: 1,
  interrupted: 130,
};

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
  queue?: boolean;
  maxGoals?: number;
}

export function addAutoCommand(program: Command): void {
  program.command('auto')
    .description('Run the plan and follow up on review findings until the chain stops')
    .option('-c, --config <path>', 'config file')
    .option('-p, --plan <path>', 'initial plan file (default: kalfa.plan.json)')
    .addOption(new Option('--resume', 'continue the most recent unfinished chain using its saved plan and limits')
      .conflicts(['plan', 'maxRounds', 'fixSeverity', 'maxCost', 'maxGoals']))
    .option('--max-rounds <n>', 'maximum follow-up rounds after the initial run', parseRounds)
    .addOption(new Option('--fix-severity <blocker|major|minor>', 'lowest finding severity to follow up')
      .choices(['blocker', 'major', 'minor']))
    .option('--max-cost <usd>', 'whole-chain cost ceiling in USD', parseCost)
    .addOption(new Option('--queue', 'plan and run each pending goal of kalfa.queue.json, each stacked on the last; --max-cost then caps the whole queue')
      .conflicts(['plan']))
    .option('--max-goals <n>', 'with --queue: stop after starting this many goals', parsePositive)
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
        if (opts.maxGoals !== undefined && !opts.queue) throw new Error('--max-goals needs --queue');
        const { config } = loadConfig(cwd, opts.config);
        // Each round reloads the config from the same file (ADR 0142).
        const configPath = opts.config ? { configPath: opts.config } : {};
        const settings: Partial<AutopilotConfig> = {};
        if (opts.maxRounds !== undefined) settings.max_rounds = opts.maxRounds;
        if (opts.fixSeverity !== undefined) settings.fix_severity = opts.fixSeverity;
        // With --queue, --max-cost is the whole queue's budget; the queue hands each chain what is left.
        if (opts.maxCost !== undefined && !opts.queue) settings.max_cost_usd = opts.maxCost;
        // The same preflight warnings `kalfa run` gives: every round's worktree
        // starts from a commit, so uncommitted edits here never reach the agents.
        if (config.isolation.mode === 'worktree' && git.isRepo(cwd) && git.hasCommits(cwd)) {
          const changes = uncommittedChanges(cwd);
          if (changes.length > 0) write(uncommittedWarning(changes));
        }
        let setupWarned = false;
        // A round's closing lines say where its files are, which depends on
        // whether autopilot's cleanup removed its worktree. They wait for
        // autopilot to report that, or for the chain to return.
        const closing = new Map<string, { workDir: string; print: (kept: boolean) => void }>();
        const settle = (runId: string, kept: boolean): void => {
          const round = closing.get(runId);
          closing.delete(runId);
          round?.print(kept);
        };
        const closingLines = (run: RunnerOptions, summary: RunSummary) => (kept: boolean): void => {
          for (const line of reviewHints(run.store.run, { kept })) write(`${line}
`);
          const inWork = (path: string): string => kept
            ? join(run.workDir ?? cwd, path) : `git show ${run.config.policy.branch}:${path}`;
          if (summary.stoppedEarly && !summary.stoppedEarly.startsWith(PROVIDER_UNAVAILABLE_PREFIX)) {
            write(`stopped early: ${summary.stoppedEarly}
`);
          }
          if (summary.counts.blocked || summary.counts.skipped || summary.counts.running) {
            write(`read ${inWork('BLOCKED.md')} for what needs you
`);
          }
          write(`read ${inWork('docs/adr/README.md')} for what it decided instead of asking
`);
          if (run.artifacts) write(`every attempt's full evidence is in ${run.artifacts.rel(run.artifacts.dir)}/artifacts/
`);
        };
        const onChainEvent = (event: JournalEvent): void => {
          if (opts.jsonl) process.stdout.write(`${JSON.stringify(event)}
`);
          if (event.type === 'auto_end') write(`${describe(event)}
`);
        };
        const rendering = {
          write,
          onEvent: createRenderer({ verbose: Boolean(opts.verbose), jsonl: Boolean(opts.jsonl) }),
          onChainEvent,
          onRoundStart: (run: RunnerOptions, workspace: Workspace) => {
            const missingSetup = setupWarned ? undefined : setupWarning(run.config.isolation.setup, workspace.workDir);
            if (missingSetup) {
              setupWarned = true;
              write(missingSetup);
            }
            if (!opts.jsonl) writeRunStart(write, run, workspace);
          },
          onWorktreeSettled: settle,
          run: async (run: RunnerOptions) => {
            const startedAt = Date.now();
            const summary = await new Runner(run).run();
            writeRunTotals(write, summary, run.store.run, startedAt);
            closing.set(run.runId, { workDir: run.workDir ?? cwd, print: closingLines(run, summary) });
            return summary;
          },
        } satisfies Partial<AutopilotOptions>;
        try {
          if (opts.queue) {
            const result = await runQueue({
              cwd, config, settings, resume: Boolean(opts.resume), signal: controller.signal, write,
              ...(opts.config ? { configPath: opts.config } : {}),
              ...(opts.maxGoals !== undefined ? { maxGoals: opts.maxGoals } : {}),
              ...(opts.maxCost !== undefined ? { maxCostUsd: opts.maxCost } : {}),
              runChain: (chain) => runAutopilot({
                ...chain, ...rendering, ...configPath,
                onChainEvent: (event) => {
                  chain.onChainEvent?.(event);
                  onChainEvent(event);
                },
              }),
            });
            process.exitCode = QUEUE_EXIT_CODE[result.reason];
            return;
          }
          const result = await runAutopilot({
            cwd, config, settings, resume: Boolean(opts.resume), ...configPath,
            ...(opts.plan ? { planPath: opts.plan } : {}),
            signal: controller.signal,
            ...rendering,
          });
          process.exitCode = EXIT_CODE[result.reason];
        } finally {
          // A round autopilot did not report on: what is on disk now is final.
          for (const [runId, { workDir }] of [...closing]) settle(runId, existsSync(workDir));
        }
      } catch (err) {
        process.stderr.write(`kalfa: ${err instanceof Error ? err.message : String(err)}\n`);
        process.exitCode = 1;
      } finally {
        process.removeListener('SIGINT', onSignal);
        process.removeListener('SIGTERM', onSignal);
      }
    });
}
