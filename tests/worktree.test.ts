import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { ConfigSchema } from '../src/config/schema.js';
import { PlanSchema } from '../src/plan/schema.js';
import { Runner, SetupError } from '../src/runner/runner.js';
import {
  WorkspaceError,
  isInside,
  prepareWorktree,
  removeRunWorktree,
  reviewHints,
  worktreePathFor,
  type Workspace,
} from '../src/runner/workspace.js';
import { StateStore, readRunRecord } from '../src/state/store.js';
import { ArtifactStore } from '../src/state/artifacts.js';
import { Journal } from '../src/journal/journal.js';
import { runDoctor } from '../src/doctor/doctor.js';
import type { AgentInvoker } from '../src/agents/provider.js';
import type { AgentRun } from '../src/types.js';

/**
 * Worktree isolation, against real git.
 *
 * The property under test is the one the user is promised: their checkout and
 * their branch are never touched, the run's commits land on its own branch in
 * a worktree outside the repository, and Kalfa's state stays in their
 * checkout where `kalfa status` looks for it.
 *
 * The repository sits one level down inside the temp directory, so the
 * default worktree root — a sibling of the repository — lands inside the temp
 * directory too and is cleaned up with it. Both directory names contain a
 * space, because Windows users' paths do.
 */

let base: string;
let repo: string;
let userBranch: string;

const gitIn = (cwd: string, args: string[]): string =>
  execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
const git = (args: string[]): string => gitIn(repo, args);

beforeEach(() => {
  base = mkdtempSync(join(tmpdir(), 'kalfa wt '));
  repo = join(base, 'my repo');
  execFileSync('git', ['init', '-q', repo]);
  git(['config', 'user.email', 'test@example.com']);
  git(['config', 'user.name', 'Test']);
  git(['config', 'commit.gpgsign', 'false']);
  // A fresh worktree checkout applies line-ending conversion; byte-for-byte
  // comparisons below are about which content, not which newline.
  git(['config', 'core.autocrlf', 'false']);
  writeFileSync(join(repo, 'seed.txt'), 'seed\n', 'utf8');
  writeFileSync(join(repo, '.gitignore'), 'node_modules/\n', 'utf8');
  git(['add', '.']);
  git(['commit', '-q', '-m', 'seed']);
  userBranch = git(['rev-parse', '--abbrev-ref', 'HEAD']);
});

afterEach(() => {
  rmSync(base, { recursive: true, force: true });
});

const ok = (): AgentRun => ({ text: 'done', ok: true, costUsd: 0.01, costKnown: true, durationMs: 5 });

/** A builder that writes into whatever directory it is handed. */
function builderWriting(dir: () => string, calls = { n: 0 }): AgentInvoker {
  return {
    label: 'stub',
    provider: 'claude',
    invoke: async (_prompt: string, opts: { cwd: string }) => {
      calls.n += 1;
      // The runner must point the agent at the work dir, not the checkout.
      expect(opts.cwd).toBe(dir());
      writeFileSync(join(opts.cwd, `work-${calls.n}.txt`), `attempt ${calls.n}\n`, 'utf8');
      return ok();
    },
  } as unknown as AgentInvoker;
}

function config(over: Record<string, unknown> = {}) {
  return ConfigSchema.parse({
    agents: { builder: { provider: 'claude' } },
    gates: [],
    policy: { review: false },
    ...over,
  });
}

function setupRun(opts: {
  runId?: string;
  configOver?: Record<string, unknown>;
  tasks?: Array<Record<string, unknown>>;
  setup?: string[];
  builder?: AgentInvoker;
  recordedPath?: string;
}) {
  const runId = opts.runId ?? 'run1';
  const cfg = config(opts.configOver);
  const ws: Workspace = prepareWorktree({
    repo,
    runId,
    policy: cfg.policy,
    isolation: cfg.isolation,
    ...(opts.recordedPath ? { recordedPath: opts.recordedPath } : {}),
  });
  const plan = PlanSchema.parse({
    version: 1,
    goal: 'test',
    tasks: opts.tasks ?? [{ id: 'T1', title: 'first' }],
  });
  const store = new StateStore(repo, runId, 'plan.json');
  const journal = new Journal(repo, runId);
  const artifacts = new ArtifactStore(repo, runId);
  const runner = new Runner({
    cwd: repo,
    workDir: ws.workDir,
    ...(opts.setup ? { setup: opts.setup } : {}),
    config: cfg,
    plan,
    planPath: 'plan.json',
    runId,
    store,
    journal,
    artifacts,
    makeInvoker: () => opts.builder ?? builderWriting(() => ws.workDir),
  });
  return { ws, runner, store, journal };
}

describe('worktree: where the run happens', () => {
  it('creates the worktree outside the repository, on the run branch', () => {
    const { ws } = setupRun({});

    expect(ws.action).toBe('created');
    expect(ws.branch).toBe('kalfa/run1');
    expect(ws.workDir).toBe(join(base, '.kalfa-worktrees', 'my repo', 'run1'));
    expect(isInside(repo, ws.workDir)).toBe(false);
    expect(gitIn(ws.workDir, ['rev-parse', '--abbrev-ref', 'HEAD'])).toBe('kalfa/run1');
    expect(readFileSync(join(ws.workDir, 'seed.txt'), 'utf8')).toBe('seed\n');
  });

  it('honours isolation.dir, resolved against the repository', () => {
    const cfg = config({ isolation: { dir: '../elsewhere' } });
    expect(worktreePathFor(repo, cfg.isolation, 'r9')).toBe(join(base, 'elsewhere', 'r9'));
  });

  it('never switches or edits the user\'s checkout, and commits land on the run branch', async () => {
    const { ws, runner } = setupRun({ tasks: [{ id: 'T1', title: 'first' }, { id: 'T2', title: 'second' }] });
    const userHead = git(['rev-parse', 'HEAD']);

    const summary = await runner.run();

    expect(summary.counts.done).toBe(2);
    // The user's checkout: same branch, same commit, nothing new on disk.
    expect(git(['rev-parse', '--abbrev-ref', 'HEAD'])).toBe(userBranch);
    expect(git(['rev-parse', 'HEAD'])).toBe(userHead);
    expect(git(['status', '--porcelain'])).toBe('');
    expect(existsSync(join(repo, 'work-1.txt'))).toBe(false);
    expect(existsSync(join(repo, 'TASKS.md'))).toBe(false);
    // The run branch: both tasks, plus Kalfa's bookkeeping, on top of the seed.
    const subjects = git(['log', '--format=%s', `${userBranch}..kalfa/run1`]).split('\n');
    expect(subjects.some((s) => s.startsWith('T1:'))).toBe(true);
    expect(subjects.some((s) => s.startsWith('T2:'))).toBe(true);
    expect(existsSync(join(ws.workDir, 'TASKS.md'))).toBe(true);
    expect(gitIn(ws.workDir, ['status', '--porcelain'])).toBe('');
  });

  it('keeps state in the main checkout and never gives the worktree a .kalfa', async () => {
    const { ws, runner } = setupRun({});
    await runner.run();

    const run = readRunRecord(repo)!;
    expect(run.isolation).toBe('worktree');
    expect(run.worktree).toBe(ws.workDir);
    expect(run.branch).toBe('kalfa/run1');
    expect(run.baseBranch).toBe(userBranch);
    expect(existsSync(join(repo, '.kalfa', 'journal.jsonl'))).toBe(true);
    expect(existsSync(join(repo, '.kalfa', 'runs', 'run1'))).toBe(true);
    expect(existsSync(join(ws.workDir, '.kalfa'))).toBe(false);
    expect(gitIn(ws.workDir, ['ls-files'])).not.toContain('.kalfa');
  });

  it('leaves uncommitted user changes out of the run, and in place', async () => {
    writeFileSync(join(repo, 'seed.txt'), 'my edit in progress\n', 'utf8');
    writeFileSync(join(repo, 'scratch.txt'), 'mine\n', 'utf8');

    const { ws, runner } = setupRun({});
    await runner.run();

    expect(readFileSync(join(ws.workDir, 'seed.txt'), 'utf8')).toBe('seed\n');
    expect(existsSync(join(ws.workDir, 'scratch.txt'))).toBe(false);
    expect(gitIn(ws.workDir, ['show', '--name-only', '--format=', 'kalfa/run1'])).not.toContain(
      'scratch.txt',
    );
    // ...and the user's own work is exactly where they left it.
    expect(readFileSync(join(repo, 'seed.txt'), 'utf8')).toBe('my edit in progress\n');
    expect(readFileSync(join(repo, 'scratch.txt'), 'utf8')).toBe('mine\n');
  });

  it('writes BLOCKED.md and parks failed work in the worktree, not the checkout', async () => {
    const { ws, runner, store } = setupRun({
      configOver: { gates: [{ name: 'fails', run: 'exit 1' }], policy: { review: false, max_attempts: 1 } },
    });
    await runner.run();

    expect(store.task('T1').status).toBe('blocked');
    expect(existsSync(join(ws.workDir, 'BLOCKED.md'))).toBe(true);
    expect(existsSync(join(repo, 'BLOCKED.md'))).toBe(false);
    const blocked = readFileSync(join(ws.workDir, 'BLOCKED.md'), 'utf8');
    // Recovery by sha: the stash stack is shared with the user's checkout.
    expect(blocked).toContain(`git stash apply ${store.task('T1').stashRef}`);
    expect(blocked).toContain(`paths are under ${repo}`);
    expect(git(['status', '--porcelain'])).toBe('');
  });

  it('refuses to write a worktree over a directory that is not one', () => {
    const cfg = config();
    const target = worktreePathFor(repo, cfg.isolation, 'run1');
    execFileSync('node', ['-e', `require('fs').mkdirSync(${JSON.stringify(target)}, { recursive: true })`]);
    writeFileSync(join(target, 'unrelated.txt'), 'x', 'utf8');

    expect(() => prepareWorktree({ repo, runId: 'run1', policy: cfg.policy, isolation: cfg.isolation })).toThrow(
      WorkspaceError,
    );
  });
});

describe('worktree: setup', () => {
  const installs =
    'node -e "require(\'fs\').mkdirSync(\'node_modules\',{recursive:true});' +
    'require(\'fs\').writeFileSync(\'node_modules/marker\',\'ok\')"';

  it('runs setup in the worktree before the first task, and records it', async () => {
    let sawInstall = false;
    const builder = {
      label: 'stub',
      provider: 'claude',
      invoke: async (_p: string, opts: { cwd: string }) => {
        sawInstall = existsSync(join(opts.cwd, 'node_modules', 'marker'));
        writeFileSync(join(opts.cwd, 'a.txt'), 'x\n', 'utf8');
        return ok();
      },
    } as unknown as AgentInvoker;

    const { ws, runner, store } = setupRun({ setup: [installs], builder });
    expect((await runner.run()).counts.done).toBe(1);

    expect(sawInstall).toBe(true);
    expect(existsSync(join(ws.workDir, 'node_modules', 'marker'))).toBe(true);
    expect(existsSync(join(repo, 'node_modules'))).toBe(false);
    expect(store.run.setupCompletedAt).toBeTruthy();
    expect(existsSync(join(repo, '.kalfa', 'runs', 'run1', 'setup', 'setup-1.stdout.log'))).toBe(true);
  });

  it('a failing setup aborts before any agent is spent, with the output kept', async () => {
    const calls = { n: 0 };
    const { ws, runner, store, journal } = setupRun({
      setup: ['node -e "console.log(\'resolving deps\'); process.exit(3)"'],
      builder: builderWriting(() => ws.workDir, calls),
    });

    await expect(runner.run()).rejects.toThrow(SetupError);

    expect(calls.n).toBe(0);
    expect(store.run.setupCompletedAt).toBeUndefined();
    const out = readFileSync(join(repo, '.kalfa', 'runs', 'run1', 'setup', 'setup-1.stdout.log'), 'utf8');
    expect(out).toContain('resolving deps');
    expect(journal.read().some((e) => e.type === 'setup_failed')).toBe(true);
    // Nothing was committed on the run branch.
    expect(git(['rev-parse', 'kalfa/run1'])).toBe(git(['rev-parse', userBranch]));
  });

  it('refuses a setup that leaves files git would commit', async () => {
    const { runner } = setupRun({
      setup: ['node -e "require(\'fs\').writeFileSync(\'build.out\',\'x\')"'],
    });

    await expect(runner.run()).rejects.toThrow(/git does not ignore/);
    expect(git(['rev-parse', 'kalfa/run1'])).toBe(git(['rev-parse', userBranch]));
  });

  // The resume the failure message suggests reuses the same worktree, and the
  // junk the failed setup left is still in it. Comparing against "what was
  // there before setup" would wave it through into the first commit.
  it('still refuses on resume, when the junk is already there before setup runs', async () => {
    const first = setupRun({ setup: ['node -e "require(\'fs\').writeFileSync(\'build.out\',\'x\')"'] });
    await expect(first.runner.run()).rejects.toThrow(/git does not ignore/);

    const second = setupRun({ setup: ['node -e "0"'], recordedPath: first.ws.workDir });
    expect(second.ws.action).toBe('reused');
    await expect(second.runner.run()).rejects.toThrow(/build\.out[\s\S]*kalfa run --new/);
    expect(git(['rev-parse', 'kalfa/run1'])).toBe(git(['rev-parse', userBranch]));
  });
});

describe('worktree: resume', () => {
  it('reuses the existing worktree', async () => {
    const first = setupRun({});
    await first.runner.run();

    const again = prepareWorktree({
      repo,
      runId: 'run1',
      policy: config().policy,
      isolation: config().isolation,
      recordedPath: first.ws.workDir,
    });
    expect(again.action).toBe('reused');
    expect(again.workDir).toBe(first.ws.workDir);
  });

  it('recreates a deleted worktree from the branch, with the earlier commits', async () => {
    const first = setupRun({ tasks: [{ id: 'T1', title: 'first' }, { id: 'T2', title: 'second' }] });
    await first.runner.run();
    const tip = git(['rev-parse', 'kalfa/run1']);
    rmSync(first.ws.workDir, { recursive: true, force: true });

    const calls = { n: 0 };
    const second = setupRun({
      tasks: [{ id: 'T1', title: 'first' }, { id: 'T2', title: 'second' }],
      recordedPath: first.ws.workDir,
      builder: builderWriting(() => first.ws.workDir, calls),
    });

    expect(second.ws.action).toBe('recreated');
    expect(gitIn(second.ws.workDir, ['rev-parse', 'HEAD'])).toBe(tip);
    await second.runner.run();
    // Both tasks were done before; nothing is redone.
    expect(calls.n).toBe(0);
    // And the base stays where the run started, not at the resumed tip.
    expect(second.store.run.baseCommit).toBe(git(['rev-parse', userBranch]));
  });

  it('refuses a recorded path that is a checkout of some other branch', () => {
    const cfg = config();
    const { ws } = setupRun({});
    gitIn(ws.workDir, ['checkout', '-q', '-b', 'something-else']);

    expect(() =>
      prepareWorktree({ repo, runId: 'run1', policy: cfg.policy, isolation: cfg.isolation, recordedPath: ws.workDir }),
    ).toThrow(/not of the run branch/);
  });
});

describe('worktree: after the run', () => {
  it('removes the worktree on request and keeps the branch', async () => {
    const { ws, runner } = setupRun({});
    await runner.run();

    expect(removeRunWorktree(repo, ws.workDir)).toBeUndefined();
    expect(existsSync(ws.workDir)).toBe(false);
    expect(git(['log', '--format=%s', 'kalfa/run1'])).toContain('T1:');
  });

  it('will not remove a worktree with uncommitted work in it', async () => {
    const { ws, runner } = setupRun({});
    await runner.run();
    writeFileSync(join(ws.workDir, 'unsaved.txt'), 'x', 'utf8');

    expect(removeRunWorktree(repo, ws.workDir)).toMatch(/kept the worktree/);
    expect(existsSync(join(ws.workDir, 'unsaved.txt'))).toBe(true);
  });

  it('tells the user where the result is and how to read it', async () => {
    const { ws, runner } = setupRun({});
    await runner.run();

    const hints = reviewHints(readRunRecord(repo)!).join('\n');
    expect(hints).toContain(ws.workDir);
    expect(hints).toContain(`git log --oneline ${userBranch}..kalfa/run1`);
    expect(hints).toContain(`git diff ${userBranch}...kalfa/run1`);
    expect(hints).toContain(`cd "${ws.workDir}"`);
  });
});

describe('worktree: config and doctor', () => {
  it('is the default', () => {
    expect(config().isolation).toMatchObject({ mode: 'worktree', dir: null, setup: [], keep: true });
  });

  it('rejects use_current_branch in worktree mode instead of failing at 3am', () => {
    expect(() => config({ policy: { review: false, use_current_branch: true } })).toThrow(
      /use_current_branch needs isolation.mode: none/,
    );
    expect(() =>
      config({ policy: { review: false, use_current_branch: true }, isolation: { mode: 'none' } }),
    ).not.toThrow();
  });

  it('doctor reports the mode, and a dirty tree only as a warning', async () => {
    writeFileSync(
      join(repo, 'kalfa.yaml'),
      'agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n',
      'utf8',
    );
    const report = await runDoctor({ cwd: repo, probe: async () => ({ found: false }) });

    const isolation = report.checks.find((c) => c.id === 'isolation')!;
    expect(isolation.status).toBe('ok');
    expect(isolation.detail).toContain('worktree');
    // kalfa.yaml itself is uncommitted: not part of the run, not a blocker.
    expect(report.checks.find((c) => c.id === 'git-clean')!.status).toBe('warn');
  });

  it('doctor reports a staged rename of a project file into .kalfa/ as a change', async () => {
    writeFileSync(
      join(repo, 'kalfa.yaml'),
      'agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n',
      'utf8',
    );
    writeFileSync(join(repo, 'SPEC.md'), '# spec\n', 'utf8');
    git(['add', 'kalfa.yaml', 'SPEC.md']);
    git(['commit', '-q', '-m', 'config and spec']);
    mkdirSync(join(repo, '.kalfa'), { recursive: true });
    git(['mv', 'SPEC.md', '.kalfa/SPEC.md']);

    const report = await runDoctor({ cwd: repo, probe: async () => ({ found: false }) });

    const clean = report.checks.find((c) => c.id === 'git-clean')!;
    expect(clean.status).toBe('warn');
    expect(clean.lines).toEqual(['R  SPEC.md -> .kalfa/SPEC.md']);
  });

  it('doctor warns when a lockfile has no setup to install it', async () => {
    writeFileSync(join(repo, 'package-lock.json'), '{}', 'utf8');
    writeFileSync(
      join(repo, 'kalfa.yaml'),
      'agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n',
      'utf8',
    );
    const report = await runDoctor({ cwd: repo, probe: async () => ({ found: false }) });

    const isolation = report.checks.find((c) => c.id === 'isolation')!;
    expect(isolation.status).toBe('warn');
    expect(isolation.remedy).toContain('npm ci');
  });
});
