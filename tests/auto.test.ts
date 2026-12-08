import { execFileSync } from 'node:child_process';
import { existsSync, linkSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, renameSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve, sep } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AgentInvoker, InvokeOptions } from '../src/agents/provider.js';
import { runAutopilot, type AutoSummary, type AutopilotOptions } from '../src/auto/index.js';
import { readChains } from '../src/auto/state.js';
import { loadConfig } from '../src/config/load.js';
import { ConfigSchema } from '../src/config/schema.js';
import { followup } from '../src/followup/followup.js';
import { collectGarbage } from '../src/gc/gc.js';
import { readLedger, writeLedger } from '../src/followup/ledger.js';
import { Journal } from '../src/journal/journal.js';
import { writeRevision } from '../src/plan/replan.js';
import { Runner, type RunnerOptions } from '../src/runner/runner.js';
import { STATE_SCHEMA_VERSION } from '../src/state/schema.js';
import { readRunRecord } from '../src/state/store.js';
import type { AgentRun, ReviewFinding } from '../src/types.js';
import { showStatus } from '../src/cli/status.js';
import { watchRun } from '../src/cli/watch.js';

let root: string;
let cwd: string;
let head: string;
let baseBranch: string;

const git = (...args: string[]): string => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
const read = (file: string): string => readFileSync(file, 'utf8');
const report = (result: AutoSummary): string => read(result.reportPath);
const chain = () => readChains(cwd)[0]!;
const major: ReviewFinding = { severity: 'major', summary: 'Handle the initial finding', file: 'tests/seed.test.ts', line: 1 };
const minor: ReviewFinding = { severity: 'minor', summary: 'Polish the name', file: 'src/ui/widget.ts', line: 2 };

function writePlan(...tasks: string[]): void {
  writeFileSync(join(cwd, 'kalfa.plan.json'), JSON.stringify({
    version: 1, goal: 'Build the seed', tasks: tasks.map((id) => ({ id, title: `Build ${id}` })),
  }));
}

beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), 'kalfa-auto-test-'));
  cwd = join(root, 'repo');
  mkdirSync(cwd);
  git('init', '-q');
  git('config', 'user.email', 'test@example.com');
  git('config', 'user.name', 'Test');
  git('config', 'commit.gpgsign', 'false');
  git('config', 'core.autocrlf', 'false');
  writeFileSync(join(cwd, 'seed.txt'), 'seed\n');
  writePlan('T1');
  git('add', '.');
  git('commit', '-qm', 'seed');
  head = git('rev-parse', 'HEAD');
  baseBranch = git('branch', '--show-current');
});

afterEach(() => rmSync(root, { recursive: true, force: true }));

function stub(invoke: (prompt: string, opts: InvokeOptions) => AgentRun): AgentInvoker {
  return { provider: 'claude', label: 'stub', invoke: async (prompt: string, opts: InvokeOptions) => invoke(prompt, opts) } as AgentInvoker;
}

const agentResult = (text: string, costUsd = 0.01): AgentRun => ({
  text, costUsd, ok: true, costKnown: true, durationMs: 1, toolEventsSupported: false,
});

function options(
  reviews: (options: RunnerOptions) => ReviewFinding[] = (run) => run.plan.parentRunId ? [] : [major],
  overrides: { autopilot?: object; policy?: object; notify?: object; isolation?: object; gates?: object[] } = {},
  shouldFix = true,
  onInvoker?: (role: 'builder' | 'reviewer', run: RunnerOptions) => void,
): AutopilotOptions {
  const config = ConfigSchema.parse({
    ...overrides, agents: { builder: { provider: 'claude' }, reviewer: { provider: 'claude' } },
    isolation: { mode: 'worktree', ...overrides.isolation },
    policy: { review: true, blocking_severity: 'blocker', ...overrides.policy },
  });
  let built = 0;
  return {
    cwd, config, write: () => undefined,
    run: async (run) => new Runner({
      ...run,
      makeInvoker: (role) => (onInvoker?.(role, run), role === 'reviewer')
        ? stub(() => agentResult(JSON.stringify({ findings: reviews(run) }), 0))
        : stub((prompt, invocation) => {
          const file = join(invocation.cwd, 'tests', 'seed.test.ts');
          mkdirSync(dirname(file), { recursive: true });
          writeFileSync(file, `// build ${++built}\n`);
          const ledger = readLedger(invocation.cwd);
          const fixes = shouldFix ? ledger.findings.filter((entry) => entry.status === 'open' && prompt.includes(entry.id)) : [];
          for (const entry of fixes) {
            entry.status = 'fixed';
            entry.test = 'tests/seed.test.ts';
          }
          if (fixes.length) writeLedger(invocation.cwd, ledger);
          return agentResult('done');
        }),
    }).run(),
  };
}

describe('autopilot', () => {
  describe('reloads kalfa.yaml before each round', () => {
    const writeConfig = (model: string, autopilot = ''): void => writeFileSync(join(cwd, 'kalfa.yaml'), [
      'agents:', '  builder:', '    provider: claude', `    model: ${model}`, '  reviewer:', '    provider: claude',
      'isolation:', '  mode: worktree', 'policy:', '  review: true', '  blocking_severity: blocker', autopilot, '',
    ].join('\n'));

    /** A chain on the checkout's kalfa.yaml whose first round ends by calling `afterFirstRound`. */
    function reloading(
      afterFirstRound: () => void, settings: AutopilotOptions['settings'] = {},
      reviews?: (run: RunnerOptions) => ReviewFinding[], shouldFix = true,
    ) {
      const builders: (string | undefined)[] = [];
      const output: string[] = [];
      const base = options(reviews, {}, shouldFix, (role, run) => {
        if (role === 'builder') builders.push(run.config.agents.builder.model);
      });
      const opts: AutopilotOptions = {
        ...base, config: loadConfig(cwd, 'kalfa.yaml').config, configPath: 'kalfa.yaml', settings,
        write: (text) => void output.push(text),
        run: async (run) => {
          const summary = await base.run!(run);
          if (!run.plan.parentRunId) afterFirstRound();
          return summary;
        },
      };
      return { opts, builders, output };
    }

    it('uses a builder edited between rounds in the next round', async () => {
      writeConfig('first-model');
      const { opts, builders } = reloading(() => writeConfig('second-model'));
      const result = await runAutopilot(opts);

      expect(result).toMatchObject({ reason: 'converged', rounds: 1 });
      // Round 0 builds T1 with the model the chain started with; round 1 builds its follow-up with the edited one.
      expect(builders).toEqual(['first-model', 'second-model']);
    });

    it('keeps the previous configuration when kalfa.yaml no longer loads, says so and journals it', async () => {
      writeConfig('first-model');
      const { opts, builders, output } = reloading(() => writeFileSync(join(cwd, 'kalfa.yaml'), 'agents: [\n'));
      const result = await runAutopilot(opts);

      expect(result).toMatchObject({ reason: 'converged', rounds: 1 });
      expect(builders).toEqual(['first-model', 'first-model']);
      const path = resolve(cwd, 'kalfa.yaml');
      let problem = '';
      try {
        loadConfig(cwd, 'kalfa.yaml');
      } catch (err) {
        problem = (err as Error).message;
      }
      expect(problem).toContain('is not valid YAML');
      expect(output).toContain(
        `kalfa.yaml no longer loads: ${problem}; keeping the configuration the chain started with\n`,
      );
      const second = chain().runs[1]!;
      expect(new Journal(cwd, second.runId).read()).toContainEqual(expect.objectContaining({
        type: 'config_reload_failed', runId: second.runId, path, problem,
      }));
      expect(output.filter((line) => line.startsWith('kalfa.yaml no longer loads:'))).toHaveLength(1);
    });

    it('keeps the command-line autopilot settings over an edited autopilot section', async () => {
      writeConfig('first-model', 'autopilot:\n  max_rounds: 1\n  fix_severity: major\n  max_cost_usd: 100\n');
      const edited = 'autopilot:\n  max_rounds: 6\n  fix_severity: blocker\n  max_cost_usd: 0.0001\n';
      const { opts, builders } = reloading(
        () => writeConfig('second-model', edited),
        { max_rounds: 1, fix_severity: 'major', max_cost_usd: 100 },
        () => [major], false,
      );
      const result = await runAutopilot(opts);

      // The edit was reloaded (the builder changed), but max_rounds, fix_severity and
      // max_cost_usd from the command line still decided how the chain ended.
      expect(builders.at(-1)).toBe('second-model');
      expect(result).toMatchObject({ reason: 'max_rounds', rounds: 1 });
      expect(chain().settings).toMatchObject({ max_rounds: 1, fix_severity: 'major', max_cost_usd: 100 });
    });
  });

  it('loads the documented defaults from a config without autopilot', () => {
    writeFileSync(join(cwd, 'kalfa.yaml'), 'agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n');
    const config = loadConfig(cwd).config;
    expect(config.policy.on_review_churn).toBe('block');
    expect(config.autopilot).toEqual({
      fix_severity: 'major', max_rounds: 6, stall_rounds: 2, max_cost_usd: null,
    });
  });

  it.each([1, 2])('lands review churn and follows up below the severity threshold with parallel=%s', async (parallel) => {
    writeFileSync(join(cwd, 'kalfa.plan.json'), JSON.stringify({
      version: 1, goal: 'Build the seed', tasks: [
        { id: 'T1', title: 'Build T1' },
        { id: 'T2', title: 'Build T2', deps: ['T1'], review: false },
      ],
    }));
    git('commit', '-qam', 'add dependent task');
    const messages = ['Handle missing keys', 'Preserve escaped values', 'Report expired sessions'];
    let review = 0;
    const result = await runAutopilot(options(
      (run) => run.plan.parentRunId ? [] : [{ ...major, summary: messages[review++]! }],
      {
        policy: { parallel, blocking_severity: 'major', on_review_churn: 'land', max_attempts: 3, review_second_opinion: false },
        autopilot: { fix_severity: 'blocker' },
        gates: [{ name: 'built', run: `node -e "require('fs').readFileSync('tests/seed.test.ts')"` }],
      },
    ));

    expect(result).toMatchObject({ reason: 'converged', rounds: 1 });
    const first = chain().runs[0]!;
    expect(git('log', '--format=%s', first.branch)).toContain('T2: Build T2');
    const taskCommit = git('log', '--format=%H', '--grep=^T1: Build T1$', first.branch);
    expect(git('show', `${taskCommit}:tests/seed.test.ts`)).toBe('// build 3');
    const board = git('show', `${first.branch}:TASKS.md`);
    expect(board).toContain('done, landed over review (3 blocking)');
    expect(board).toContain('## Landed over review');
    expect(board).toContain(`.kalfa/runs/${first.runId}/artifacts/T1/`);
    for (const message of messages) expect(board).toContain(message);
    expect(new Journal(cwd, first.runId).read()).toContainEqual(expect.objectContaining({
      type: 'task_landed_over_review', runId: first.runId, taskId: 'T1', attempts: 3, findings: expect.any(Array),
    }));

    const ledger = JSON.parse(git('show', `${first.branch}:kalfa.findings.json`));
    expect(ledger.findings).toEqual(messages.map((message) => expect.objectContaining({
      task: 'T1', message, status: 'open', severity: 'major', landedOverReview: true,
    })));
    expect(new Set(ledger.findings.map((entry: { id: string }) => entry.id)).size).toBe(3);

    // Standalone followup can also read the first round after its state has been archived.
    expect(followup({ cwd, runId: first.runId, force: true, write: () => undefined })).toBe(0);
    expect(readLedger(cwd).findings).toEqual(ledger.findings);
  });

  it('refuses an isolation directory redirected inside the checkout before starting a chain', async () => {
    const alias = join(root, 'isolated');
    const missing = 'new-worktrees';
    symlinkSync(cwd, alias, 'junction');
    const before = git('status', '--porcelain');

    await expect(runAutopilot(options(() => [], { isolation: { dir: join(alias, missing) } })))
      .rejects.toThrow('autopilot requires an isolation.dir outside the user checkout');

    expect(existsSync(join(cwd, missing))).toBe(false);
    expect(git('branch', '--list', 'kalfa/*')).toBe('');
    expect(git('status', '--porcelain')).toBe(before);
  });

  describe('startPoint', () => {
    let side: string;
    let planFile: string;

    beforeEach(() => {
      // A commit on a branch that is never checked out.
      side = git('commit-tree', git('rev-parse', 'HEAD^{tree}'), '-p', head, '-m', 'side commit');
      git('branch', 'side', side);
      planFile = join(root, 'plans', 'goal.plan.json');
      mkdirSync(dirname(planFile), { recursive: true });
      writeFileSync(planFile, JSON.stringify({ version: 1, goal: 'Build from side', tasks: [{ id: 'S1', title: 'Build S1' }] }));
    });

    it('starts round zero at the given commit without touching the user checkout', async () => {
      const result = await runAutopilot({
        ...options(() => []), planPath: planFile, startPoint: { sha: side, baseBranch: 'side' },
      });

      expect(result).toMatchObject({ chainId: chain().chainId, reason: 'converged', rounds: 0, costUsd: expect.any(Number) });
      const first = chain().runs[0]!;
      expect(result.finalBranch).toBe(first.branch);
      expect(first.startPoint).toBe(side);
      expect(() => git('merge-base', '--is-ancestor', side, first.branch)).not.toThrow();
      expect(git('log', '--format=%s', first.branch)).toContain('S1: Build S1');
      expect(git('rev-parse', 'HEAD')).toBe(head);
      expect(git('branch', '--show-current')).toBe(baseBranch);
      expect(chain()).toMatchObject({ baseCommit: side, baseBranch: 'side', planPath: planFile, plan: { goal: 'Build from side' } });
    });

    it('records an explicit baseBranch of HEAD verbatim in the saved chain', async () => {
      const result = await runAutopilot({
        ...options(() => []), planPath: planFile, startPoint: { sha: side, baseBranch: 'HEAD' },
      });

      expect(result.reason).toBe('converged');
      expect(chain()).toMatchObject({ baseCommit: side, baseBranch: 'HEAD' });
    });

    it.each(['0123456789abcdef0123456789abcdef01234567', 'no-such-ref', '--all'])(
      'throws for an unresolvable start point %s before creating a branch or worktree', async (sha) => {
        const branches = git('branch', '--list');
        const worktrees = git('worktree', 'list', '--porcelain');

        await expect(runAutopilot({ ...options(() => []), planPath: planFile, startPoint: { sha, baseBranch: 'side' } }))
          .rejects.toThrow(`autopilot start point ${JSON.stringify(sha)} does not resolve to a commit`);

        expect(git('branch', '--list')).toBe(branches);
        expect(git('worktree', 'list', '--porcelain')).toBe(worktrees);
        expect(readChains(cwd)).toEqual([]);
        expect(git('rev-parse', 'HEAD')).toBe(head);
      },
    );

    it('ignores startPoint on resume', async () => {
      const controller = new AbortController();
      const base = options(() => []);
      const first = await runAutopilot({
        ...base, signal: controller.signal,
        run: async (run) => { controller.abort(); return base.run!(run); },
      });
      expect(first.reason).toBe('interrupted');
      const result = await runAutopilot({ ...options(() => []), resume: true, startPoint: { sha: side, baseBranch: 'side' } });

      expect(result.reason).toBe('converged');
      expect(chain()).toMatchObject({ baseCommit: head, baseBranch });
      expect(chain().runs[0]!.startPoint).toBe(head);
      expect(() => git('merge-base', '--is-ancestor', side, chain().runs[0]!.branch)).toThrow();
    });
  });

  it('checks the destination again before creating a worktree', async () => {
    const alias = join(root, 'isolated');
    const missing = 'new-worktrees';
    const opts = options(() => [], { isolation: { dir: join(alias, missing) } });
    const result = await runAutopilot({
      ...opts,
      write: (line) => {
        if (line.startsWith('round 0 ')) symlinkSync(cwd, alias, 'junction');
      },
    });

    expect(result).toMatchObject({ reason: 'interrupted', detail: 'autopilot requires a worktree outside the user checkout' });
    expect(existsSync(join(cwd, missing))).toBe(false);
    expect(git('branch', '--list', 'kalfa/*')).toBe('');
    expect(git('status', '--porcelain')).toBe('');
  });

  it.each(['TASKS.md', 'BLOCKED.md', 'docs/adr'] as const)(
    'refuses a linked bookkeeping path introduced after startup at %s',
    async (path) => {
      const target = join(cwd, path === 'docs/adr' ? 'README.md' : path);
      writeFileSync(target, 'user content\n');
      const before = git('status', '--porcelain');
      const result = await runAutopilot({
        ...options(() => [{ ...major, severity: 'blocker' }], {
          policy: { max_attempts: 1, stash_failed_work: false },
        }),
        onEvent: (event) => {
          if (event.type !== 'run_start') return;
          const output = join(event.workDir!, path);
          rmSync(output, { recursive: path === 'docs/adr', force: true });
          if (path === 'docs/adr') symlinkSync(cwd, output, 'junction');
          else linkSync(target, output);
        },
      });

      expect(read(target)).toBe('user content\n');
      expect(git('status', '--porcelain')).toBe(before);
      expect(git('rev-parse', 'HEAD')).toBe(head);
      expect(git('branch', '--show-current')).toBe(baseBranch);
      expect(result.reason).toBe('interrupted');
      expect(result.detail).toContain('generated path');
      expect(report(result)).toMatch(/^# interrupted/);
    },
  );

  it('refuses a parallel lane directory redirected into the checkout', async () => {
    const result = await runAutopilot({
      ...options(() => [], { policy: { parallel: 2 } }),
      onEvent: (event) => {
        if (event.type === 'run_start') symlinkSync(cwd, `${event.workDir}.tasks`, 'junction');
      },
    });

    expect(result.reason).toBe('interrupted');
    expect(result.detail).toMatch(/symbolic link/);
    expect(git('status', '--porcelain')).toBe('');
    expect(git('branch', '--list', 'kalfa/*--*')).toBe('');
  });

  it.each([false, true])('commits replans inside the active worktree (follow-up round: %s)', async (followupRound) => {
    const externalPlan = join(root, 'external-plan.json');
    const original = read(join(cwd, 'kalfa.plan.json'));
    writeFileSync(externalPlan, original);
    const opts = options(() => [major], { policy: { max_attempts: 1 } });
    const result = await runAutopilot({
      ...opts,
      planPath: followupRound ? 'kalfa.plan.json' : externalPlan,
      run: (run) => {
        if (Boolean(run.plan.parentRunId) !== followupRound) return opts.run!(run);
        const blocked = run.plan.tasks[0]!.id;
        let built = false;
        return new Runner({
          ...run,
          makeInvoker: (role) => role === 'reviewer'
            ? stub(() => agentResult('{"findings":[]}'))
            : stub((_prompt, invocation) => {
              if (!built) {
                built = true;
                return { ...agentResult('could not finish'), ok: false };
              }
              writeFileSync(join(invocation.cwd, 'revised.txt'), 'implemented\n');
              if (followupRound) {
                const ledger = readLedger(invocation.cwd);
                for (const entry of ledger.findings) {
                  entry.status = 'fixed';
                  entry.test = 'tests/seed.test.ts';
                }
                writeLedger(invocation.cwd, ledger);
              }
              return agentResult('done');
            }),
          makePlanner: () => stub(() => agentResult(JSON.stringify({
            tasks: [{ id: 'Replacement', title: 'Complete the revised task' }],
            changes: [{ kind: 'rewrite', task: blocked, into: ['Replacement'], why: 'smaller scope' }],
          }))),
        }).run();
      },
    });

    const round = chain().runs.at(-1)!;
    const filename = followupRound ? 'kalfa.plan.json' : 'external-plan.json';
    const revised = JSON.parse(git('show', `${round.branch}:${filename}`));
    expect(revised.tasks.map((task: { id: string }) => task.id)).toEqual(['Replacement']);
    expect(readRunRecord(cwd)?.tasks.Replacement?.status).toBe('done');
    expect(read(join(cwd, 'kalfa.plan.json'))).toBe(original);
    expect(read(externalPlan)).toBe(original);
    expect(git('status', '--porcelain')).toBe('');
    expect(result.rounds).toBe(followupRound ? 1 : 0);
  });

  it('stacks two real run branches, reports the work, and leaves the user checkout alone', async () => {
    const inbox = join(root, 'inbox.jsonl');
    const hook = join(root, 'notify.cjs');
    writeFileSync(hook, `const fs = require('node:fs'); fs.appendFileSync(${JSON.stringify(inbox)}, JSON.stringify(JSON.parse(fs.readFileSync(0, 'utf8'))) + '\\n');`);
    const opts = options(undefined, { notify: { command: `node "${hook}"` }, isolation: { keep: false } });
    writeFileSync(join(cwd, 'seed.txt'), 'user edit\n');
    writeFileSync(join(cwd, 'local.txt'), 'untracked user file\n');
    const before = git('status', '--porcelain');
    const result = await runAutopilot(opts);
    const [first, second] = chain().runs;
    expect(result.reason).toBe('converged');
    expect(result.rounds).toBe(1);
    expect(report(result).split('\n')[0]).toMatch(/^# converged/);
    expect(report(result)).toContain('tests/seed.test.ts');
    expect(report(result)).toContain(`git diff ${head}...${second!.branch}`);
    expect(git('log', '-1', '--format=%s', first!.branch)).toBe(`kalfa: follow up review findings of run ${first!.runId}`);
    expect(git('rev-parse', first!.branch)).toBe(second!.startPoint);
    expect(git('merge-base', first!.branch, second!.branch)).toBe(second!.startPoint);
    expect(git('diff-tree', '--no-commit-id', '--name-only', '-r', first!.branch).split('\n')).toEqual([
      `docs/review/findings-${first!.runId}.md`, 'kalfa.findings.json', 'kalfa.plan.json',
    ]);
    expect(readRunRecord(cwd)?.parentRunId).toBe(first!.runId);
    expect(second!.fixed).toBe(1);
    expect(existsSync(first!.worktree)).toBe(false);
    expect(existsSync(second!.worktree)).toBe(false);
    expect(git('rev-parse', 'HEAD')).toBe(head);
    expect(git('branch', '--show-current')).toBe(baseBranch);
    expect(git('status', '--porcelain')).toBe(before);
    expect(read(join(cwd, 'seed.txt'))).toBe('user edit\n');
    const deliveries = read(inbox).trim().split('\n').map((line) => JSON.parse(line));
    expect(deliveries.map((event) => event.event)).toEqual(['completed', 'completed', 'auto_end']);
    expect(deliveries.at(-1)).toMatchObject({ chainId: result.chainId, reason: 'converged', finalBranch: second!.branch });
    const journal = new Journal(cwd, result.chainId).read().filter((event) => event.type.startsWith('auto_'));
    expect(journal.map((event) => event.type)).toEqual(['auto_start', 'auto_round', 'auto_followup', 'auto_round', 'auto_end']);
    expect(journal[2]).toMatchObject({ open: { major: 1, minor: 0, blocker: 0 }, tasksPlanned: 1 });
    let status = '';
    expect(showStatus({ cwd, json: false, planPath: 'kalfa.plan.json', write: (text) => { status += text; } })).toBe(0);
    expect(status.split('\n').filter((line) => line.startsWith('autopilot '))).toEqual([
      `autopilot ${chain().chainId} · round 1 of at most 6 · ended`,
    ]);
    let watched = '';
    expect(await watchRun({ cwd, tty: false, json: false, write: (text) => { watched += text; } })).toBe(0);
    expect(watched).toContain('ended · converged');
    expect(watched).toContain(`autopilot ${chain().chainId} started`);
    expect(watched).toContain('planned 1 follow-up task(s)');
    expect(watched).toContain(`round 1 · run ${chain().runs[1]!.runId}`);
    await expect(runAutopilot({ ...opts, resume: true })).rejects.toThrow(/already ended.*converged/);
  });

  it('reports sub-threshold findings without starting another run', async () => {
    const result = await runAutopilot(options(() => [minor]));
    expect(result).toMatchObject({ reason: 'converged', rounds: 0 });
    expect(chain().residual).toEqual([expect.objectContaining({ severity: 'minor' })]);
    expect(report(result)).toContain('src/ui/widget.ts:2 · Polish the name');
  });

  it('splits a large area with A1 and keeps sub-threshold findings out of the follow-up plan', async () => {
    const findings = Array.from({ length: 8 }, (_, index): ReviewFinding => ({
      severity: 'major', summary: `Finding ${index}`, file: `src/ui/file${index}.ts`, line: 1,
    }));
    const result = await runAutopilot(options((run) => run.plan.parentRunId ? [] : [...findings, minor], {
      policy: { followup_max_findings_per_task: 3 },
    }));
    const plan = JSON.parse(git('show', `${chain().runs[0]!.branch}:kalfa.plan.json`));
    expect(result.reason).toBe('converged');
    expect(plan.tasks.map((task: { files: string[] }) => task.files.length)).toEqual([3, 3, 2]);
    expect(JSON.stringify(plan)).not.toContain(minor.summary);
    expect(report(result)).toContain(minor.summary);
  });

  it.each([
    ['max_rounds', { max_rounds: 1, stall_rounds: 1, max_cost_usd: 0.02 }, 1],
    ['stalled', { stall_rounds: 1 }, 1],
    ['cost', { max_cost_usd: 0.01 }, 0],
  ] as const)('ends with %s and a report', async (reason, autopilot, rounds) => {
    const result = await runAutopilot(options(() => [major], { autopilot }, false));
    expect(result).toMatchObject({ reason, rounds });
    expect(chain().endReason).toBe(reason);
    expect(report(result)).toContain(major.summary);
  });

  it('uses the autopilot round cap even after the standalone followup cap', async () => {
    const result = await runAutopilot(options(
      (run) => run.plan.tasks[0]?.id.startsWith('F2.') ? [] : [major],
      { policy: { max_followup_rounds: 1 } },
    ));
    expect(result).toMatchObject({ reason: 'converged', rounds: 2 });
  });

  it('reports an early stop by the real runner before inspecting convergence', async () => {
    const result = await runAutopilot(options(() => [], { policy: { max_run_cost_usd: 0.01 } }));
    expect(result.reason).toBe('run_stopped');
    expect(report(result)).toMatch(/^# run stopped early/);
  });

  it('carries blocked tasks into the report and still follows up their findings', async () => {
    const result = await runAutopilot(options(
      (run) => run.plan.parentRunId ? [] : [{ ...major, severity: 'blocker' }],
      { policy: { max_attempts: 1, abort_after_consecutive_blocks: 2 } },
    ));
    expect(result).toMatchObject({ reason: 'converged', rounds: 1 });
    expect(chain().runs[0]!.blocked).toEqual([expect.objectContaining({ taskId: 'T1', parked: expect.any(String) })]);
    expect(report(result)).toContain('## Blocked tasks');
    expect(report(result)).toContain(chain().runs[0]!.blocked[0]!.parked);
  });

  it('classifies a provider-unavailable runner result', async () => {
    const opts = options();
    const result = await runAutopilot({
      ...opts,
      run: async (run) => {
        const result = await opts.run!(run);
        return { ...result, stoppedEarly: 'provider unavailable: claude: login expired' };
      },
    });
    expect(result.reason).toBe('provider_unavailable');
    expect(report(result)).toContain('login expired');
  });

  it('reports a follow-up refusal without creating a child branch', async () => {
    const result = await runAutopilot({
      ...options(), followup: ({ write }) => { write('follow-up refused\n'); return 1; },
    });
    expect(result.reason).toBe('followup_failed');
    expect(chain().runs).toHaveLength(1);
    expect(report(result)).toContain('follow-up refused');
  });

  it('resumes after output was written but before the follow-up commit', async () => {
    const controller = new AbortController();
    const opts = options();
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      followup: (args) => {
        const code = followup(args);
        controller.abort();
        return code;
      },
    });
    const first = chain().runs[0]!;
    expect(paused.reason).toBe('interrupted');
    expect(report(paused)).toMatch(/^# interrupted/);
    expect(chain().phase).toBe('followup');
    expect(existsSync(join(first.worktree, 'kalfa.plan.json'))).toBe(true);
    expect(git('log', '-1', '--format=%s', first.branch)).not.toContain('follow up review');
    const resumed = await runAutopilot({
      ...opts, resume: true,
      run: (run) => {
        expect(run.plan.parentRunId).toBe(first.runId);
        return opts.run!(run);
      },
    });
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'converged', rounds: 1 });
    expect(git('log', '-1', '--format=%s', first.branch)).toBe(`kalfa: follow up review findings of run ${first.runId}`);
  });

  it('settles a worktree once when resuming a follow-up that recorded no stop', async () => {
    const controller = new AbortController();
    const opts = options(undefined, { isolation: { keep: false } });
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      followup: (args) => {
        const code = followup(args);
        controller.abort();
        return code;
      },
    });
    const first = chain().runs[0]!;
    expect(chain().phase).toBe('followup');
    // Simulate a process that died before recording its stop.
    const chainFile = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
    const saved = JSON.parse(read(chainFile));
    delete saved.lastStop;
    writeFileSync(chainFile, JSON.stringify(saved));

    const settled: [string, boolean][] = [];
    const resumed = await runAutopilot({
      ...opts, resume: true, onWorktreeSettled: (runId, kept) => settled.push([runId, kept]),
    });
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'converged', rounds: 1 });
    expect(existsSync(first.worktree)).toBe(false);
    expect(settled.filter(([runId]) => runId === first.runId)).toEqual([[first.runId, false]]);
    expect(settled).toHaveLength(2);
  });

  it('settles a resumed follow-up round once when its settlement callback stops the invocation', async () => {
    const controller = new AbortController();
    const opts = options(undefined, { isolation: { keep: false } });
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      followup: (args) => {
        const code = followup(args);
        controller.abort();
        return code;
      },
    });
    const first = chain().runs[0]!;
    expect(paused.reason).toBe('interrupted');
    expect(chain().phase).toBe('followup');

    const stop = new AbortController();
    const settled: [string, boolean][] = [];
    const resumed = await runAutopilot({
      ...opts, resume: true, signal: stop.signal,
      onWorktreeSettled: (runId, kept) => {
        settled.push([runId, kept]);
        stop.abort();
      },
    });
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'interrupted' });
    expect(chain().runs).toHaveLength(2);
    expect(git('branch', '--list', chain().runs[1]!.branch)).toBe('');
    expect(existsSync(first.worktree)).toBe(false);
    expect(settled).toEqual([[first.runId, false]]);
  });

  it('uses the completed run when interruption precedes the follow-up checkpoint', async () => {
    const controller = new AbortController();
    const opts = options();
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      onEvent: (event) => {
        if (event.type === 'run_end') controller.abort();
      },
    });
    expect(paused.reason).toBe('interrupted');
    expect(chain().phase).toBe('run');
    expect(readRunRecord(cwd)?.finishedAt).toBeTruthy();
    const resumed = await runAutopilot({
      ...opts, resume: true,
      run: (run) => {
        expect(run.plan.parentRunId).toBe(paused.chainId);
        return opts.run!(run);
      },
    });
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'converged', rounds: 1 });
  });

  it('resumes the interrupted run in place and preserves its completed task', async () => {
    writePlan('T1', 'T2');
    const controller = new AbortController();
    const opts = options(() => []);
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      onEvent: (event) => {
        if (event.type === 'task_done' && event.taskId === 'T1') controller.abort();
      },
    });
    const first = readRunRecord(cwd)!;
    expect(paused.reason).toBe('interrupted');
    expect(first.tasks.T1?.status).toBe('done');
    expect(first.tasks.T2?.status).not.toBe('done');
    const resumed = await runAutopilot({ ...opts, resume: true });
    const finished = readRunRecord(cwd)!;
    expect(resumed).toMatchObject({ reason: 'converged', rounds: 0, chainId: paused.chainId });
    expect(finished.runId).toBe(first.runId);
    expect(finished.tasks.T1?.commit).toBe(first.tasks.T1?.commit);
    expect(finished.tasks.T2?.status).toBe('done');
    expect(finished.stoppedEarly).toBeUndefined();
  });

  it.each([
    ['an explicit lastStop', false, 'interrupted'],
    ['no lastStop and the round running', true, 'the previous invocation exited before recording a stop'],
  ])('prints a resume line, not the previous end, when resuming with %s', async (_, crashed, reason) => {
    writePlan('T1', 'T2');
    const inbox = join(root, 'inbox.jsonl');
    const hook = join(root, 'notify.cjs');
    writeFileSync(hook, `const fs = require('node:fs'); fs.appendFileSync(${JSON.stringify(inbox)}, JSON.stringify(JSON.parse(fs.readFileSync(0, 'utf8'))) + '\\n');`);
    const controller = new AbortController();
    const opts = options(() => [], { notify: { command: `node "${hook}"` } });
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      onEvent: (event) => {
        if (event.type === 'task_done' && event.taskId === 'T1') controller.abort();
      },
    });
    expect(paused.reason).toBe('interrupted');
    expect(chain()).toMatchObject({ phase: 'run', lastStop: 'interrupted' });
    if (crashed) {
      // Simulate a process that died mid-round before recording its stop.
      const chainFile = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
      const saved = JSON.parse(read(chainFile));
      delete saved.lastStop;
      saved.runs[0].status = 'running';
      writeFileSync(chainFile, JSON.stringify(saved));
    }
    rmSync(inbox, { force: true });

    const log: string[] = [];
    const resumed = await runAutopilot({
      ...opts, resume: true,
      write: (message) => { log.push(message); },
      onChainEvent: (event) => { log.push(`event:${event.type}`); },
    });
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'converged', rounds: 0 });
    const resumeLine = `resuming chain ${paused.chainId} at round 0 (run), last stopped: ${reason}\n`;
    expect(log.filter((line) => line === resumeLine)).toHaveLength(1);
    const roundStart = log.findIndex((line) => line.startsWith('round 0 · run '));
    expect(roundStart).toBeGreaterThan(log.indexOf(resumeLine));
    const beforeRound = log.slice(0, roundStart);
    expect(beforeRound).not.toContain('event:auto_end');
    expect(beforeRound.join('')).not.toContain('Autopilot report:');
    expect(beforeRound.join('')).not.toContain('exited before recording a stop.');
    expect(log.filter((line) => line === 'event:auto_end')).toHaveLength(1);
    expect(log.indexOf('event:auto_end')).toBeGreaterThan(roundStart);
    const ends = read(inbox).trim().split('\n').map((line) => JSON.parse(line)).filter((event) => event.event === 'auto_end');
    expect(ends).toEqual([expect.objectContaining({ chainId: paused.chainId, reason: 'converged' })]);
  });

  it('resumes a run interrupted during its final task even when that task blocks on abort', async () => {
    const controller = new AbortController();
    const opts = options(() => [], { policy: { max_attempts: 1 } });
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      run: (run) => new Runner({
        ...run,
        makeInvoker: () => stub(() => {
          controller.abort();
          return { ...agentResult('aborted'), ok: false };
        }),
      }).run(),
    });
    expect(paused.reason).toBe('interrupted');
    expect(readRunRecord(cwd)?.stoppedEarly).toBe('aborted by user');
    const resumed = await runAutopilot({ ...opts, resume: true });
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'converged', rounds: 0 });
    expect(readRunRecord(cwd)?.tasks.T1?.status).toBe('done');
  });

  it('resumes an archived interrupted round after a separate run finishes', async () => {
    writePlan('T1', 'T2');
    const controller = new AbortController();
    const opts = options(() => []);
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      onEvent: (event) => {
        if (event.type === 'task_done' && event.taskId === 'T1') controller.abort();
      },
    });
    const first = readRunRecord(cwd)!;
    expect(paused.reason).toBe('interrupted');
    expect(first).toMatchObject({ finishedAt: expect.any(String), stoppedEarly: 'aborted by user' });
    expect(first.tasks.T1?.status).toBe('done');
    expect(first.tasks.T1?.attempts).toHaveLength(1);
    expect(first.tasks.T2?.status).not.toBe('done');
    const firstState = read(join(cwd, '.kalfa', 'state.json'));

    // The intervening run uses a different plan at the same path.
    writePlan('X1');
    const separate = await runAutopilot(options(() => []));
    const separateRecord = readRunRecord(cwd)!;
    const separateState = read(join(cwd, '.kalfa', 'state.json'));
    expect(separate).toMatchObject({ reason: 'converged', chainId: separateRecord.runId });
    expect(separateRecord.runId).not.toBe(first.runId);
    expect(read(join(cwd, '.kalfa', 'runs', first.runId, 'state.json'))).toBe(firstState);

    const resumed = await runAutopilot({ ...opts, resume: true });
    const finished = readRunRecord(cwd)!;
    expect(resumed).toMatchObject({ reason: 'converged', chainId: paused.chainId, costUsd: 0.02 });
    expect(finished.runId).toBe(first.runId);
    expect(finished.tasks.T1).toEqual(first.tasks.T1);
    expect(finished.tasks.T2?.status).toBe('done');
    expect(finished.tasks.X1).toBeUndefined();
    expect(git('log', '--format=%s', readChains(cwd).find((c) => c.chainId === paused.chainId)!.runs[0]!.branch)).toContain('T2: Build T2');
    expect(read(join(cwd, '.kalfa', 'runs', separateRecord.runId, 'state.json'))).toBe(separateState);
  });

  it('refuses to resume a started round zero whose chain has no saved plan', async () => {
    writePlan('T1', 'T2');
    const controller = new AbortController();
    const opts = options(() => []);
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      onEvent: (event) => {
        if (event.type === 'task_done' && event.taskId === 'T1') controller.abort();
      },
    });
    expect(paused.reason).toBe('interrupted');
    const chainFile = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
    const saved = JSON.parse(read(chainFile));
    expect(saved.plan).toBeDefined();
    delete saved.plan;
    writeFileSync(chainFile, JSON.stringify(saved));
    writePlan('X1');

    const resumed = await runAutopilot({ ...opts, resume: true });
    expect(resumed.reason).toBe('interrupted');
    expect(resumed.detail).toContain('has no saved copy of its initial plan');
    expect(readRunRecord(cwd)?.tasks.X1).toBeUndefined();
    expect(readRunRecord(cwd)?.tasks.T2?.status).not.toBe('done');
  });

  const stripChainPlan = (chainId: string): Record<string, unknown> => {
    const chainFile = join(cwd, '.kalfa', 'auto', `${chainId}.json`);
    const saved = JSON.parse(read(chainFile));
    expect(saved.plan).toBeDefined();
    const plan = saved.plan;
    delete saved.plan;
    writeFileSync(chainFile, JSON.stringify(saved));
    return plan;
  };

  const pauseAfterT1 = async (opts: AutopilotOptions): Promise<AutoSummary> => {
    const controller = new AbortController();
    const paused = await runAutopilot({
      ...opts, signal: controller.signal,
      onEvent: (event) => {
        if (event.type === 'task_done' && event.taskId === 'T1') controller.abort();
      },
    });
    expect(paused.reason).toBe('interrupted');
    return paused;
  };

  it('resumes a legacy chain interrupted after a replan from the round\'s revision-zero plan', async () => {
    writePlan('T1', 'T2');
    const original = JSON.parse(read(join(cwd, 'kalfa.plan.json')));
    const opts = options(() => []);
    const paused = await pauseAfterT1(opts);
    const first = readRunRecord(cwd)!;
    expect(first.tasks.T1?.status).toBe('done');

    // The replanner's on-disk result: revision zero, the active revision, and the record pointing at it.
    const runDir = join(cwd, '.kalfa', 'runs', first.runId);
    mkdirSync(runDir, { recursive: true });
    const revised = { ...original, tasks: [original.tasks[0], { id: 'T2b', title: 'Build T2b' }] };
    writeRevision(runDir, 1, revised, '# Revision 1\n', original);
    const stateFile = join(cwd, '.kalfa', 'state.json');
    const state = JSON.parse(read(stateFile));
    state.activePlan = { path: `.kalfa/runs/${first.runId}/plan.rev-1.json`, revision: 1 };
    writeFileSync(stateFile, JSON.stringify(state));
    stripChainPlan(paused.chainId);
    writePlan('X1');

    const resumed = await runAutopilot({ ...opts, resume: true });
    const finished = readRunRecord(cwd)!;
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'converged' });
    expect(finished.runId).toBe(first.runId);
    expect(finished.tasks.T1).toEqual(first.tasks.T1);
    expect(finished.tasks.T2b?.status).toBe('done');
    expect(finished.tasks.T2?.status).not.toBe('done');
    expect(finished.tasks.X1).toBeUndefined();
    expect(new Journal(cwd, first.runId).read()).toContainEqual(expect.objectContaining({ type: 'plan_resumed', revision: 1 }));
    expect(readChains(cwd)[0]!.plan?.tasks.map((task) => task.id)).toEqual(['T1', 'T2']);
  });

  it('saves a legacy chain\'s fallback plan before round zero creates run state', async () => {
    const opts = options(() => []);
    const append = Journal.prototype.event;
    const journalEvents = vi.spyOn(Journal.prototype, 'event').mockImplementation(function (this: Journal, type, fields) {
      if (type === 'auto_round') throw new Error('injected failure before round zero started');
      append.call(this, type, fields);
    });
    let paused: AutoSummary;
    try {
      paused = await runAutopilot(opts);
    } finally {
      journalEvents.mockRestore();
    }
    expect(paused.reason).toBe('interrupted');
    expect(readRunRecord(cwd)).toBeUndefined();
    stripChainPlan(paused.chainId);

    // Read the chain from disk inside the runner, before autopilot's interruption handling saves it again,
    // so the assertion stands for a process that dies hard once run state exists.
    let savedBeforeRun: string[] | undefined;
    const crashed = await runAutopilot({
      ...opts, resume: true, run: async () => {
        savedBeforeRun = readChains(cwd).find((c) => c.chainId === paused.chainId)?.plan?.tasks.map((task) => task.id);
        throw new Error('injected crash after run state was created');
      },
    });
    expect(savedBeforeRun).toEqual(['T1']);
    expect(crashed).toMatchObject({ reason: 'interrupted', detail: 'injected crash after run state was created' });
    expect(readRunRecord(cwd)?.runId).toBe(paused.chainId);
    expect(chain().plan?.tasks.map((task) => task.id)).toEqual(['T1']);
    writePlan('X1');

    const resumed = await runAutopilot({ ...opts, resume: true });
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'converged' });
    expect(readRunRecord(cwd)?.tasks.T1?.status).toBe('done');
    expect(readRunRecord(cwd)?.tasks.X1).toBeUndefined();
  });

  /**
   * The recovery for a current round zero whose custom plan path is `path`, which holds
   * the inherited temporary directory. The command ends with `--plan` and the exact path:
   * bare when it holds only characters the platform's shells take literally (on POSIX
   * that includes `@`, `%`, `+`, `=` and `,`), otherwise in the platform's quotes. On
   * Windows, a path no shell takes literally gets the snapshot edit instead (ADRs 0112, 0115).
   */
  const expectPlanArgument = (detail: string | undefined, runId: string, path: string, cwdPath: string): void => {
    const windows = process.platform === 'win32';
    if (windows && (/[$`%!"\u2018-\u201E]/.test(path) || (!/[ \t]/.test(path) && /[\^&|<>()]/.test(path)))) {
      const file = join(cwdPath, '.kalfa', 'auto', `${runId}.json`);
      expect(detail).not.toContain('--plan');
      expect(detail).toContain(`put that plan in the "plan" field of ${file}, then run kalfa auto --resume`);
      return;
    }
    const plain = windows ? /^[A-Za-z0-9_.:\\/-]+$/ : /^[A-Za-z0-9_@%+=:,./-]+$/;
    const quoted = windows ? `"${path}"` : `'${path.replace(/'/g, `'\\''`)}'`;
    const expected = `kalfa run --run-id ${runId} --plan ${plain.test(path) ? path : quoted}`;
    expect(detail?.slice(-expected.length)).toBe(expected);
  };

  const namesCustomPlan = async (): Promise<void> => {
    const custom = join(cwd, 'plans', 'custom.json');
    mkdirSync(dirname(custom), { recursive: true });
    writePlan('T1', 'T2');
    writeFileSync(custom, read(join(cwd, 'kalfa.plan.json')));
    const opts = options(() => []);
    const paused = await pauseAfterT1({ ...opts, planPath: 'plans/custom.json' });
    stripChainPlan(paused.chainId);

    const resumed = await runAutopilot({ ...opts, resume: true });
    expect(resumed.reason).toBe('interrupted');
    expect(resumed.detail).toContain('has no saved copy of its initial plan');
    expectPlanArgument(resumed.detail, paused.chainId, custom, cwd);
  };

  it('names --plan when a legacy chain\'s current round zero started from a custom plan', namesCustomPlan);

  it('names --plan for a custom plan when the temporary directory holding the repository has spaces', async () => {
    const spaced = join(root, 'Temp Dir', 'repo');
    mkdirSync(dirname(spaced));
    renameSync(cwd, spaced);
    cwd = spaced;
    await namesCustomPlan();
  });

  it.each(['build+cache', 'build%cache', 'a@b,c=d'])(
    'names the recovery for a custom plan when the temporary directory holding the repository is under %s',
    async (dir) => {
      const moved = join(root, dir, 'repo');
      mkdirSync(dirname(moved));
      renameSync(cwd, moved);
      cwd = moved;
      await namesCustomPlan();
    },
  );

  /**
   * Pauses a legacy chain whose current round zero started from `plans/custom.json`, then
   * points the chain's recorded plan path at `fixed`, an absolute path that does not hold
   * the inherited temporary directory, so its rendering does not depend on TMPDIR or TEMP.
   */
  const resumeWithRecordedPlanPath = async (fixed: string): Promise<{ detail: string | undefined; chainId: string; chainFile: string }> => {
    const custom = join(cwd, 'plans', 'custom.json');
    mkdirSync(dirname(custom), { recursive: true });
    writePlan('T1', 'T2');
    writeFileSync(custom, read(join(cwd, 'kalfa.plan.json')));
    const opts = options(() => []);
    const paused = await pauseAfterT1({ ...opts, planPath: 'plans/custom.json' });
    stripChainPlan(paused.chainId);
    const chainFile = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
    const saved = JSON.parse(read(chainFile));
    expect(saved.planPath).toBe(custom);
    writeFileSync(chainFile, JSON.stringify({ ...saved, planPath: fixed }));

    const resumed = await runAutopilot({ ...opts, resume: true });
    expect(resumed.reason).toBe('interrupted');
    expect(resumed.detail).toContain(`has no saved copy of its initial plan, and ${fixed} `);
    return { detail: resumed.detail, chainId: paused.chainId, chainFile };
  };

  // Each rendering is spelled out per platform rather than derived from a shell classification.
  it.each([
    { dir: 'build+cache', posix: 'bare', win32: 'quoted' },
    { dir: 'build%cache', posix: 'bare', win32: 'snapshot' },
    { dir: 'a@b,c=d', posix: 'bare', win32: 'quoted' },
  ] as const)(
    'renders the exact recovery for a plan path under a controlled parent named $dir',
    async ({ dir, posix, win32 }) => {
      const fixed = resolve(sep, 'kalfa-fixtures', dir, 'repo', 'plans', 'custom.json');
      expect(fixed).not.toMatch(/[ \t'"$`!]/);
      const { detail, chainId, chainFile } = await resumeWithRecordedPlanPath(fixed);
      const form = process.platform === 'win32' ? win32 : posix;
      if (form === 'snapshot') {
        expect(detail).not.toContain('--plan');
        expect(detail?.endsWith(`; put that plan in the "plan" field of ${chainFile}, then run kalfa auto --resume`)).toBe(true);
        return;
      }
      const literal = form === 'bare' ? fixed : `"${fixed}"`;
      expect(detail?.endsWith(`resume the run with kalfa run --run-id ${chainId} --plan ${literal}`)).toBe(true);
    },
  );

  it.each(['custom $HOME.json', 'custom %PATH%.json'])(
    'gives the snapshot edit for a current round zero whose plan path (%s) no Windows shell takes literally',
    async (name) => {
      const custom = join(cwd, 'My Repo plans', name);
      mkdirSync(dirname(custom), { recursive: true });
      writePlan('T1', 'T2');
      writeFileSync(custom, read(join(cwd, 'kalfa.plan.json')));
      const opts = options(() => []);
      const paused = await pauseAfterT1({ ...opts, planPath: `My Repo plans/${name}` });
      stripChainPlan(paused.chainId);

      const resumed = await runAutopilot({ ...opts, resume: true });
      expect(resumed.reason).toBe('interrupted');
      expect(resumed.detail).toContain('has no saved copy of its initial plan');
      if (process.platform === 'win32') {
        const file = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
        expect(resumed.detail).not.toContain('--plan');
        expect(resumed.detail).toContain(`put that plan in the "plan" field of ${file}, then run kalfa auto --resume`);
      } else {
        expectPlanArgument(resumed.detail, paused.chainId, custom, cwd);
      }
    },
  );

  it.each(['pre^fix.json', 'a&b.json', 'x(1).json'])(
    'gives the snapshot edit for a whitespace-free plan path (%s) cmd.exe changes at the npm shim on Windows',
    async (name) => {
      const custom = join(cwd, 'plans', name);
      mkdirSync(dirname(custom), { recursive: true });
      writePlan('T1', 'T2');
      writeFileSync(custom, read(join(cwd, 'kalfa.plan.json')));
      const opts = options(() => []);
      const paused = await pauseAfterT1({ ...opts, planPath: `plans/${name}` });
      stripChainPlan(paused.chainId);

      const resumed = await runAutopilot({ ...opts, resume: true });
      expect(resumed.reason).toBe('interrupted');
      expect(resumed.detail).toContain('has no saved copy of its initial plan');
      // PowerShell keeps the double quotes only around an argument with whitespace.
      if (process.platform === 'win32' && !/[ \t]/.test(custom)) {
        const file = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
        expect(resumed.detail).not.toContain('--plan');
        expect(resumed.detail).toContain(`put that plan in the "plan" field of ${file}, then run kalfa auto --resume`);
      } else {
        expectPlanArgument(resumed.detail, paused.chainId, custom, cwd);
      }
    },
  );

  it.each(['pre\uFEFF^fix.json', 'pre\u00A0^fix.json'])(
    'gives the snapshot edit on Windows for an absolute plan path whose only whitespace-like character (%j) PowerShell may not quote',
    async (name) => {
      const custom = join(cwd, 'plans', name);
      mkdirSync(dirname(custom), { recursive: true });
      writePlan('T1', 'T2');
      writeFileSync(custom, read(join(cwd, 'kalfa.plan.json')));
      const opts = options(() => []);
      const paused = await pauseAfterT1({ ...opts, planPath: `plans/${name}` });
      stripChainPlan(paused.chainId);
      // The chain records the plan's absolute path, which holds the temporary directory
      // and so may hold ordinary spaces. Point it at a fixed absolute path whose only
      // whitespace-like character is the one under test; the recovery only names that path.
      const chainFile = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
      const saved = JSON.parse(read(chainFile));
      expect(saved.planPath).toBe(custom);
      const fixed = resolve(sep, 'kalfa-fixtures', 'plans', name);
      expect(fixed).not.toMatch(/[ \t]/);
      saved.planPath = fixed;
      writeFileSync(chainFile, JSON.stringify(saved));

      const resumed = await runAutopilot({ ...opts, resume: true });
      expect(resumed.reason).toBe('interrupted');
      expect(resumed.detail).toContain(`has no saved copy of its initial plan, and ${fixed} `);
      if (process.platform === 'win32') {
        // Windows PowerShell 5.1 may pass this argument to npm's shim unquoted, and cmd.exe strips the caret.
        expect(resumed.detail).not.toContain('--plan');
        expect(resumed.detail).toContain(`put that plan in the "plan" field of ${chainFile}, then run kalfa auto --resume`);
      } else {
        expectPlanArgument(resumed.detail, paused.chainId, fixed, cwd);
      }
    },
  );

  it("quotes a custom plan path containing spaces in the current round zero's resume command", async () => {
    // The repository sits under a parent whose name holds `%`, which on Windows rules out
    // any command for the recorded absolute path, so this test fails there unless the
    // substitution below takes effect (20261207-095021:F6.3:1). On POSIX `%` is literal.
    const percent = mkdtempSync(join(tmpdir(), 'kalfa 100%-'));
    try {
      const moved = join(percent, 'repo');
      renameSync(cwd, moved);
      cwd = moved;
      const custom = join(cwd, 'my plans', 'custom plan.json');
      mkdirSync(dirname(custom), { recursive: true });
      writePlan('T1', 'T2');
      writeFileSync(custom, read(join(cwd, 'kalfa.plan.json')));
      const opts = options(() => []);
      const paused = await pauseAfterT1({ ...opts, planPath: 'my plans/custom plan.json' });
      stripChainPlan(paused.chainId);
      // The recorded absolute path holds the `%` parent (and the inherited temporary
      // directory), which rules out any command on Windows. Point it at a controlled,
      // shell-safe parent so only the spaces under test decide the rendering.
      const chainFile = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
      const saved = JSON.parse(read(chainFile));
      expect(saved.planPath).toBe(custom);
      expect(saved.planPath).toContain('%');
      const fixed = resolve(sep, 'kalfa-fixtures', 'my plans', 'custom plan.json');
      writeFileSync(chainFile, JSON.stringify({ ...saved, planPath: fixed }));

      const resumed = await runAutopilot({ ...opts, resume: true });
      const quoted = process.platform === 'win32' ? `"${fixed}"` : `'${fixed}'`;
      expect(resumed.reason).toBe('interrupted');
      expect(resumed.detail).toContain(`kalfa run --run-id ${paused.chainId} --plan ${quoted}`);
    } finally {
      rmSync(percent, { recursive: true, force: true });
    }
  });

  it('points an archived legacy round zero back to kalfa auto --resume, which keeps its task state', async () => {
    writePlan('T1', 'T2');
    const opts = options(() => []);
    const paused = await pauseAfterT1(opts);
    const first = readRunRecord(cwd)!;
    const original = stripChainPlan(paused.chainId);
    writePlan('X1');
    const separate = await runAutopilot(options(() => []));
    expect(separate.reason).toBe('converged');
    expect(readRunRecord(cwd)!.runId).not.toBe(first.runId);

    const refused = await runAutopilot({ ...opts, resume: true });
    const chainFile = join(cwd, '.kalfa', 'auto', `${paused.chainId}.json`);
    expect(refused).toMatchObject({ chainId: paused.chainId, reason: 'interrupted' });
    expect(refused.detail).toContain('has no saved copy of its initial plan');
    expect(refused.detail).not.toContain('kalfa run --run-id');
    expect(refused.detail).toContain(`put that plan in the "plan" field of ${chainFile}, then run kalfa auto --resume`);

    // Follow the instruction.
    const saved = JSON.parse(read(chainFile));
    writeFileSync(chainFile, JSON.stringify({ ...saved, plan: original }));
    const resumed = await runAutopilot({ ...opts, resume: true });
    const finished = readRunRecord(cwd)!;
    expect(resumed).toMatchObject({ chainId: paused.chainId, reason: 'converged' });
    expect(finished.runId).toBe(first.runId);
    expect(finished.tasks.T1).toEqual(first.tasks.T1);
    expect(finished.tasks.T2?.status).toBe('done');
    expect(finished.tasks.X1).toBeUndefined();
  });

  it.each([
    ['max_rounds', { max_rounds: 0, max_cost_usd: 0.01 }],
    ['cost', { max_cost_usd: 0.01 }],
    ['followup_failed', {}],
  ] as const)('reports %s when review evidence is unreadable', async (reason, autopilot) => {
    const opts = options(() => [major], { autopilot });
    const result = await runAutopilot({
      ...opts,
      run: async (run) => {
        const summary = await opts.run!(run);
        writeFileSync(join(run.artifacts.attemptDir('T1', 1), 'review.findings.json'), '{');
        return summary;
      },
    });
    expect(result).toMatchObject({ reason, rounds: 0 });
    expect(report(result)).toContain('review.findings.json is not valid JSON');
    expect(chain().runs).toHaveLength(1);
  });

  it('reconciles an unjournaled running round on resume', async () => {
    const opts = options(() => []);
    const append = Journal.prototype.event;
    const journalEvents = vi.spyOn(Journal.prototype, 'event').mockImplementation(function (this: Journal, type, fields) {
      if (type === 'auto_round') throw new Error('injected failure before appending auto_round');
      append.call(this, type, fields);
    });
    let paused: AutoSummary;
    try {
      paused = await runAutopilot(opts);
    } finally {
      journalEvents.mockRestore();
    }

    expect(paused).toMatchObject({ reason: 'interrupted', detail: 'injected failure before appending auto_round' });
    expect(chain().runs[0]?.status).toBe('running');
    const journal = new Journal(cwd, paused.chainId);
    expect(journal.read().some((event) => event.type === 'auto_round')).toBe(false);

    const aborted = await runAutopilot({
      ...opts, resume: true, onRoundStart: () => { throw new Error('interrupted again'); },
    });
    expect(aborted.reason).toBe('interrupted');
    const resumed = await runAutopilot({ ...opts, resume: true });
    expect(resumed).toMatchObject({ reason: 'converged', chainId: paused.chainId });
    const events = journal.read();
    expect(events.filter((event) => event.type === 'auto_round')).toEqual([expect.objectContaining({
      chainId: paused.chainId, runId: paused.chainId, round: 0, branch: chain().runs[0]?.branch,
    })]);
    expect(events.findIndex((event) => event.type === 'auto_round'))
      .toBeLessThan(events.findIndex((event) => event.type === 'run_start'));
  });

  it.each(['chain state', 'report'] as const)('refuses to write %s through a linked directory', async (destination) => {
    const target = join(cwd, 'user-files');
    mkdirSync(target);
    writeFileSync(join(target, 'REPORT.md'), 'user content\n');
    const auto = join(cwd, '.kalfa', 'auto');
    if (destination === 'chain state') {
      mkdirSync(dirname(auto));
      symlinkSync(target, auto, 'junction');
    }

    await expect(runAutopilot({
      ...options(() => []),
      onRoundStart: ({ runId }) => {
        if (destination === 'report') symlinkSync(target, join(auto, runId), 'junction');
      },
    })).rejects.toThrow('generated path contains a symbolic link');
    expect(readdirSync(target)).toEqual(['REPORT.md']);
    expect(read(join(target, 'REPORT.md'))).toBe('user content\n');
  });
});

describe('isolation.gc.auto at chain end', () => {
  /** An older, finished run fabricated beside the chain: a real worktree on its own branch, and its archived state. */
  function fabricateRun(id: string): string {
    const worktree = join(root, '.kalfa-worktrees', 'repo', id);
    git('worktree', 'add', '-q', '-b', `kalfa/${id}`, worktree, 'HEAD');
    const runDir = join(cwd, '.kalfa', 'runs', id);
    mkdirSync(runDir, { recursive: true });
    writeFileSync(join(runDir, 'state.json'), JSON.stringify({
      schemaVersion: STATE_SCHEMA_VERSION, runId: id, startedAt: '2020-01-01T00:00:00Z', finishedAt: '2020-01-01T01:00:00Z',
      planPath: 'kalfa.plan.json', branch: `kalfa/${id}`, isolation: 'worktree', worktree, tasks: {},
    }));
    return worktree;
  }
  const kalfaBranches = (): string[] => git('branch', '--list', 'kalfa/*', '--format=%(refname:short)').split('\n').filter(Boolean);

  it('removes the worktrees of older finished runs once the chain ends, and keeps every branch', async () => {
    const old = ['20200101-000001', '20200101-000002'].map(fabricateRun);
    const out: string[] = [];
    const result = await runAutopilot({
      ...options(() => [], { isolation: { gc: { auto: true, keep: 0 } } }), write: (text) => out.push(text),
    });

    expect(result.reason).toBe('converged');
    for (const worktree of old) expect(existsSync(worktree)).toBe(false);
    // The chain's own run is the current run, which gc never touches.
    expect(existsSync(chain().runs[0]!.worktree)).toBe(true);
    expect(kalfaBranches()).toEqual(expect.arrayContaining(['kalfa/20200101-000001', 'kalfa/20200101-000002', chain().runs[0]!.branch]));
    expect(out.join('')).toMatch(/^gc: removed 2 worktrees, freed \d+(\.\d)? (B|KB|MB)$/m);
    // REPORT.md was written before the collection, and gc did not change it.
    expect(report(result)).toMatch(/^# converged/);
  });

  it('collects nothing when isolation.gc is absent or auto is not set', async () => {
    const old = fabricateRun('20200101-000001');
    const out: string[] = [];
    const absent = await runAutopilot({ ...options(() => []), write: (text) => out.push(text) });
    expect(absent.reason).toBe('converged');
    expect(existsSync(old)).toBe(true);

    const unset = await runAutopilot({ ...options(() => [], { isolation: { gc: { keep: 0 } } }), write: (text) => out.push(text) });
    expect(unset.reason).toBe('converged');
    expect(existsSync(old)).toBe(true);
    expect(out.join('')).not.toContain('gc:');
  });

  it('does not collect when the chain is interrupted', async () => {
    const old = fabricateRun('20200101-000001');
    const controller = new AbortController();
    const collect = vi.fn(collectGarbage);
    const opts = options(undefined, { isolation: { gc: { auto: true, keep: 0 } } });
    const paused = await runAutopilot({
      ...opts, signal: controller.signal, collectGarbage: collect,
      followup: (args) => {
        const code = followup(args);
        controller.abort();
        return code;
      },
    });
    expect(paused.reason).toBe('interrupted');
    expect(collect).not.toHaveBeenCalled();
    expect(existsSync(old)).toBe(true);
  });

  it('reports a gc failure as a warning and keeps the chain result', async () => {
    const out: string[] = [];
    const result = await runAutopilot({
      ...options(() => [], { isolation: { gc: { auto: true } } }), write: (text) => out.push(text),
      collectGarbage: () => {
        throw new Error('disk on fire');
      },
    });
    expect(result.reason).toBe('converged');
    expect(out.join('')).toContain('kalfa: warning: gc failed: disk on fire');
    expect(chain().endReason).toBe('converged');
  });
});
