import { afterEach, describe, expect, it, vi } from 'vitest';
import { execFileSync, spawn } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { delimiter, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { parse as parseYaml } from 'yaml';
import { AGENT_SKILL, EXAMPLE_CONFIG, EXAMPLE_PLAN } from '../src/config/templates.js';
import { ConfigSchema } from '../src/config/schema.js';
import { QueueStateSchema } from '../src/queue/state.js';
import { LEDGER_FILE, REOPEN_LINE_WINDOW } from '../src/followup/ledger.js';
import { CHALLENGES_TITLE, DEFAULT_MAX_FOLLOWUP_ROUNDS, PLAN_FILE, readRunFindings } from '../src/followup/followup.js';
import { DEFAULT_GRACE_MS } from '../src/runner/stop.js';
import { blockedBranchFor, interruptedBranchFor, laneBranch } from '../src/runner/lanes.js';
import { buildProgram } from '../src/cli/program.js';
import { DEFAULT_PANEL_PORT } from '../src/panel/command.js';
import { ArgvError, buildArgv, EXCLUDED, findCommand } from '../src/panel/commands.js';
import { MAX_FINISHED_JOBS, MAX_OUTPUT_BYTES, type JobView } from '../src/panel/jobs.js';
import type { Spawner } from '../src/panel/route.js';
import { LOOPBACK, originAllowed } from '../src/panel/security.js';
import { createPanelServer, type PanelServer } from '../src/panel/server.js';
import { raw } from './panel-http.js';
import { cleanup, gitRepo, put } from './panel-repo.js';

/**
 * SPEC "Docs": the README and the operator skill must describe `kalfa stop`,
 * status liveness, `kalfa followup` and its ledger, `max_followup_rounds` and
 * `max_chain_cost_usd`, accurately to the code. These checks tie the wording
 * to the constants and schema it describes, so a change to either side that
 * leaves the docs behind fails here.
 */

const README = readFileSync(fileURLToPath(new URL('../README.md', import.meta.url)), 'utf8');
const MAIN = readFileSync(fileURLToPath(new URL('../src/cli/program.ts', import.meta.url)), 'utf8');
const GIT_TS = readFileSync(fileURLToPath(new URL('../src/git/git.ts', import.meta.url)), 'utf8');
const WORKSPACE_TS = readFileSync(fileURLToPath(new URL('../src/runner/workspace.ts', import.meta.url)), 'utf8');
const RUNNER_TS = readFileSync(fileURLToPath(new URL('../src/runner/runner.ts', import.meta.url)), 'utf8');
const SECURITY_TS = readFileSync(fileURLToPath(new URL('../src/panel/security.ts', import.meta.url)), 'utf8');
const JOBS_TS = readFileSync(fileURLToPath(new URL('../src/panel/jobs.ts', import.meta.url)), 'utf8');
const PACKAGE = JSON.parse(
  readFileSync(fileURLToPath(new URL('../package.json', import.meta.url)), 'utf8'),
) as Record<string, unknown>;

/** The README section that starts at `## <title>`, up to the next `## ` heading. */
function readmeSection(title: string, readme: string = README): string {
  const start = readme.search(new RegExp(`^## ${title}\\r?$`, 'm'));
  expect(start).toBeGreaterThanOrEqual(0);
  const end = readme.indexOf('\n## ', start + 1);
  return readme.slice(start, end === -1 ? undefined : end);
}

/** The block comment at the top of git.ts, before the first export. */
const GIT_HEADER = GIT_TS.slice(0, GIT_TS.indexOf('export '));

describe('the documented commands and settings exist in the code', () => {
  it('registers kalfa stop and kalfa followup with the documented options', () => {
    expect(MAIN).toContain(".command('stop')");
    expect(MAIN).toContain(".command('followup')");
    expect(MAIN).toContain("'--run-id <id>', 'the run to follow up");
  });

  it('accepts both policy keys, with max_followup_rounds defaulting to the documented 3', () => {
    const base = parseYaml(EXAMPLE_CONFIG) as { policy: Record<string, unknown> };
    const parsed = ConfigSchema.parse({ ...base, policy: { ...base.policy, max_chain_cost_usd: 100 } });
    expect(parsed.policy.max_chain_cost_usd).toBe(100);
    expect(parsed.policy.max_followup_rounds).toBe(DEFAULT_MAX_FOLLOWUP_ROUNDS);
    expect(DEFAULT_MAX_FOLLOWUP_ROUNDS).toBe(3);
  });
});

describe.each([
  ['README.md', README],
  ['AGENT_SKILL', AGENT_SKILL],
])('%s', (_name, text) => {
  it('describes kalfa stop: tree kill, journal event, resumable', () => {
    expect(text).toContain('kalfa stop');
    expect(text).toContain('taskkill /PID <pid> /T /F');
    expect(text).toContain(`${DEFAULT_GRACE_MS / 1000} second`);
    expect(text).toContain('run_stopped');
    expect(text).toContain('kalfa run --run-id <id>');
  });

  it('describes status liveness', () => {
    expect(text).toContain('interrupted');
    expect(text).toContain('.kalfa/run.lock');
    expect(text).toMatch(/"live": true\|false/);
  });

  it('describes kalfa followup and the ledger', () => {
    expect(text).toContain('kalfa followup');
    expect(text).toContain(LEDGER_FILE);
    expect(text).toContain(PLAN_FILE);
    expect(text).toContain('<runId>:<task>:<n>');
    expect(text).toContain('docs/review/findings-<runId>.md');
    expect(text).toContain('parentRunId');
    expect(text).toContain(CHALLENGES_TITLE);
    expect(text).toContain(`within ${REOPEN_LINE_WINDOW}`);
  });

  it('describes the round cap and the chain cost cap', () => {
    expect(text).toContain('max_followup_rounds');
    expect(text).toMatch(new RegExp(`max_followup_rounds\`?\\s+\\(default \`?${DEFAULT_MAX_FOLLOWUP_ROUNDS}\`?\\)`));
    expect(text).toContain('residual risk');
    expect(text).toContain('max_chain_cost_usd');
  });
});

describe('README: ledger ids', () => {
  it('documents the id format of every entry readRunFindings produces, including earlier-attempt blockers', () => {
    const run = '20261201-120000';
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-ledger-ids-'));
    try {
      const write = (rel: string, value: unknown): void => {
        mkdirSync(join(dir, rel, '..'), { recursive: true });
        writeFileSync(join(dir, rel), JSON.stringify(value));
      };
      write('.kalfa/state.json', {
        schemaVersion: 2, runId: run, startedAt: '2026-12-01T12:00:00.000Z', finishedAt: '2026-12-01T13:00:00.000Z',
        planPath: 'kalfa.plan.json', replans: [],
        tasks: {
          T1: {
            id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0,
            landedOverReview: { attempts: 2, blockingSeverity: 'major', findings: [], evidenceDir: `.kalfa/runs/${run}/artifacts/T1` },
          },
        },
      });
      write(`.kalfa/runs/${run}/artifacts/T1/1/review.findings.json`, {
        findings: [{ severity: 'blocker', summary: 'blocker from the first attempt' }],
      });
      write(`.kalfa/runs/${run}/artifacts/T1/2/review.findings.json`, {
        findings: [{ severity: 'minor', summary: 'finding from the last attempt' }],
      });

      const ids = readRunFindings(dir, run).findings.map((finding) => finding.id);
      expect(ids.sort()).toEqual([`${run}:T1:1`, `${run}:T1:a1:1`]);

      const text = README.replace(/\s+/g, ' ');
      expect(text).toContain("A finding from the task's last reviewed attempt is `<runId>:<task>:<n>`");
      expect(text).toContain('carried forward from an earlier attempt of a task landed over review is `<runId>:<task>:a<attempt>:<n>`');
      const fill = (format: string, attempt: number): string => format
        .replace('<runId>', run).replace('<task>', 'T1').replace('<attempt>', String(attempt)).replace('<n>', '1');
      expect(fill('<runId>:<task>:<n>', 2)).toBe(`${run}:T1:1`);
      expect(fill('<runId>:<task>:a<attempt>:<n>', 1)).toBe(`${run}:T1:a1:1`);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe('README', () => {
  it('lists stop, followup and auto in the command table', () => {
    expect(README).toMatch(/^\| `kalfa stop` \|/m);
    expect(README).toMatch(/^\| `kalfa followup \[--run-id <id>\] \[--force\]` \|/m);
    expect(README).toMatch(/^\| `kalfa auto` \|/m);
  });

  it('shows both new policy keys in the configuration example', () => {
    expect(README).toMatch(/^ {2}# max_chain_cost_usd: /m);
    expect(README).toMatch(new RegExp(`^ {2}max_followup_rounds: ${DEFAULT_MAX_FOLLOWUP_ROUNDS} `, 'm'));
  });

  it('prints the status chain total line the way status renders it', () => {
    expect(README).toMatch(/chain total \$\d+\.\d{4} over \d+ run\(s\), following up /);
    expect(README).toContain('chainCostUsd');
  });
});

describe('SPEC R6: what Kalfa deletes, forces and rewrites is stated precisely', () => {
  // The placeholders the docs use name the real branch shapes the lanes create.
  // Review finding 20261203-124337:R6:3: the helpers alone say nothing about
  // the docs, so the patterns are built from them and looked for in README
  // Safety and the git.ts header.
  it('names the lane branch shapes the code creates', () => {
    expect(laneBranch('kalfa/r', 'T1')).toBe('kalfa/r--T1');
    expect(blockedBranchFor('kalfa/r', 'T1')).toBe('kalfa/r--T1-blocked');
    expect(interruptedBranchFor('kalfa/r', 'T1')).toBe('kalfa/r--T1-interrupted');

    const lane = laneBranch('<run-branch>', '<task>');
    const blocked = blockedBranchFor('<run-branch>', '<task>');
    const interrupted = interruptedBranchFor('<run-branch>', '<task>');
    expect(blocked.startsWith(lane)).toBe(true);
    expect(interrupted.startsWith(lane)).toBe(true);
    const interruptedSuffix = interrupted.slice(lane.length);

    const safety = readmeSection('Safety').replace(/\s+/g, ' ');
    const header = GIT_HEADER.replace(/\s*\*\s*/g, ' ');
    for (const text of [safety, header]) {
      expect(text).toContain(`\`${lane}\``);
      expect(text).toContain(`\`${blocked}\``);
      expect(text).toContain(`\`${interruptedSuffix}\``);
    }
  });

  it('README Safety no longer claims Kalfa never deletes a branch or force-removes a worktree', () => {
    const safety = readmeSection('Safety');
    expect(safety).not.toMatch(/never does:[^.]*delete\s+a\s+branch/);
    expect(safety).not.toMatch(/never does:[^.]*force-remove\s+a\s+worktree/);
    expect(safety).not.toMatch(/never does:[^.]*rewrite\s+history/);
  });

  it('README Safety says the run branch, your branches and the run worktree are never deleted, forced or rewritten', () => {
    const safety = readmeSection('Safety').replace(/\s+/g, ' ');
    expect(safety).toContain(
      "it never deletes, force-moves or rewrites the run branch (`kalfa/<run-id>`), any of your branches, or the run's worktree",
    );
  });

  it('README Safety names the lane scratch exception and every forcing command used on it', () => {
    const safety = readmeSection('Safety').replace(/\s+/g, ' ');
    expect(safety).toContain('lane scratch branch `<run-branch>--<task>`');
    expect(safety).toContain('`<run-branch>--<task>-blocked` or `-interrupted`');
    for (const cmd of ['`git rebase`', '`git branch -D`', '`git worktree remove --force --force`', '`git branch -f`']) {
      expect(safety).toContain(cmd);
    }
  });

  it('the git.ts header no longer says nothing there rewrites history', () => {
    expect(GIT_HEADER).not.toContain('Nothing here rewrites history');
  });

  it('the git.ts header states the same rule and the same exception', () => {
    const header = GIT_HEADER.replace(/\s*\*\s*/g, ' ');
    expect(header).toContain(
      "nothing here deletes, force-moves or rewrites the run branch, the user's branches or the run's worktree",
    );
    expect(header).toContain('lane scratch branch (`<run-branch>--<task>`)');
    for (const cmd of ['rebased', '`branch -D`', '`worktree remove --force --force`', '`branch -f`']) {
      expect(header).toContain(cmd);
    }
    // Every forcing call the header owns up to is really in git.ts.
    expect(GIT_TS).toContain("['branch', '-D', name]");
    expect(GIT_TS).toContain("['branch', '-f', name, sha]");
    expect(GIT_TS).toContain("'worktree', 'remove', '--force', '--force'");
  });
});

describe('F1.1: the run branch and run worktree guarantees name their two exceptions', () => {
  // R6:1 — `isolation.keep: false` removes the finished run worktree (unforced),
  // and a sequential run soft-resets the run branch over a worker's own commit.
  it('README Safety and the git.ts header qualify the run worktree removal and the soft reset', () => {
    const safety = readmeSection('Safety').replace(/\s+/g, ' ');
    const header = GIT_HEADER.replace(/\s*\*\s*/g, ' ');
    expect(safety).not.toContain('the run branch is only ever added to');
    expect(header).not.toContain('the run branch is only ever added to');

    expect(safety).toContain('`isolation.keep: false`');
    expect(safety).toContain('`git worktree remove`, never forced');
    expect(safety).toContain('`git reset --soft`');
    expect(safety).toContain("the worker's own commit");
    expect(header).toContain('`isolation.keep: false`');
    expect(header).toContain('`worktree remove`, never forced');
    expect(header).toContain('`reset --soft`');
    expect(header).toContain("the worker's own commit");

    // The two operations really are the ones the docs describe.
    expect(GIT_TS).toContain("git(['worktree', 'remove', path], cwd)");
    expect(GIT_TS).toContain("git(['reset', '--soft', sha], cwd)");
    expect(WORKSPACE_TS).toContain('git.removeWorktree(repo, path)');
    expect(MAIN).toContain('!config.isolation.keep');
    expect(RUNNER_TS).toContain('git.softResetTo(cwd, headBefore)');
  });

  // R6:2 — landing rebases the lane; a conflicting rebase retries by
  // discarding the lane and re-cutting it with `git worktree add -B`, without
  // landing or parking the lane's commit.
  it('README Safety and the git.ts header describe rebase as landing and cleanup on retry, with worktree add -B', () => {
    const safety = readmeSection('Safety').replace(/\s+/g, ' ');
    const header = GIT_HEADER.replace(/\s*\*\s*/g, ' ');
    for (const text of [safety, header]) {
      expect(text).not.toContain("That happens only once the lane's work is committed elsewhere");
      expect(text).toContain('rebased onto the run branch as part of landing');
      expect(text).toContain('after the lane has landed or been parked');
      expect(text).toContain('a retry after a failed landing');
      expect(text).toContain('neither landed nor parked');
    }
    expect(safety).toContain('`git worktree add -B`');
    expect(header).toContain('`worktree add -B`');

    expect(GIT_TS).toContain("'worktree', 'add', '-B', branch, path, startPoint");
    expect(RUNNER_TS).toContain('const rebased = git.rebaseOnto(lane.worktree, tip)');
    expect(RUNNER_TS).toContain('if (ctx.lane) discardLane(lanes, ctx.lane);');
  });
});

describe('F2.1: the soft reset and the landing retry are described as the runner does them', () => {
  // 20261203-134720:F1.1:2 — the runner resets straight to the SHA saved at the
  // start of the attempt, so every commit the worker made comes off at once.
  it('README Safety and the git.ts header say the soft reset returns the branch to its pre-attempt tip', () => {
    const safety = readmeSection('Safety').replace(/\s+/g, ' ');
    const header = GIT_HEADER.replace(/\s*\*\s*/g, ' ');
    for (const text of [safety, header]) {
      expect(text).not.toContain('back by that one commit');
      expect(text).not.toContain('back by that commit');
      expect(text).toContain('pre-attempt tip');
      expect(text).toContain('however many commits the worker made');
    }
    expect(RUNNER_TS).toContain('if (git.headSha(cwd) !== headBefore) {');
    expect(RUNNER_TS).toContain('git.softResetTo(cwd, headBefore)');
  });

  // 20261203-134720:F1.1:3 — the attempt's pre-gate diff.patch is captured
  // before landing, and landing.conflict.txt is added beside it, both only
  // when artifacts are enabled; the conflict is not the only evidence.
  it('README Safety and git.ts no longer call the conflict the only evidence of a discarded lane', () => {
    const safety = readmeSection('Safety').replace(/\s+/g, ' ');
    const gitText = GIT_TS.replace(/\s*\*\s*/g, ' ');
    for (const text of [safety, gitText]) {
      expect(text).not.toContain('only the conflict is saved as evidence');
      expect(text).not.toContain('only the conflict is kept as evidence');
      expect(text).not.toContain('only the conflict or failed gates kept as evidence');
    }
    expect(safety).toContain("scratch branch is discarded without its commit being landed or parked");
    expect(safety).toContain('with artifacts enabled');
    expect(safety).toContain('`diff.patch`');
    expect(safety).toContain('`landing.conflict.txt`');

    expect(RUNNER_TS).toContain("this.opts.artifacts.write(taskId, attempt, 'diff.patch'");
    expect(RUNNER_TS).toContain("this.opts.artifacts?.write(task.id, attempt, 'landing.conflict.txt', f.conflict)");
  });
});

/**
 * Review finding 20261203-134720:F1.1:1. The wording checks above tie the
 * docs to strings in the code; these drive the documented `isolation.keep:
 * false` cleanup through the real `kalfa run` entry point, in a subprocess, with
 * a stand-in `claude` on PATH that writes one file. A clean finished worktree
 * is removed with `git worktree remove` and the run branch kept; one with
 * uncommitted work (`commit_per_task: false` leaves the worker's file
 * uncommitted) is refused by the unforced remove, kept, and reported. The
 * soft reset and the conflicting-landing retry are exercised through the
 * runner in tests/runner.test.ts ("a worker that commits its own work") and
 * tests/parallel.test.ts ("parallel: landing").
 */
describe('F2.3: kalfa run with isolation.keep: false, through the CLI', () => {
  const MAIN_TS = fileURLToPath(new URL('../src/cli/main.ts', import.meta.url));
  const TSX = pathToFileURL(createRequire(import.meta.url).resolve('tsx')).href;

  const gitIn = (cwd: string, ...args: string[]): string =>
    execFileSync('git', args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] }).trim();

  /** A repo with a committed config and plan, and a fake claude in `bin`. */
  const setup = (base: string, commitPerTask: boolean): { repo: string; bin: string } => {
    const repo = join(base, 'repo');
    const bin = join(base, 'bin');
    mkdirSync(repo);
    mkdirSync(bin);
    gitIn(repo, 'init', '-q');
    gitIn(repo, 'config', 'user.email', 'test@example.com');
    gitIn(repo, 'config', 'user.name', 'Test');
    gitIn(repo, 'config', 'commit.gpgsign', 'false');
    gitIn(repo, 'config', 'core.autocrlf', 'false');
    writeFileSync(join(repo, 'seed.txt'), 'seed\n', 'utf8');
    writeFileSync(
      join(repo, 'kalfa.yaml'),
      'agents:\n  builder:\n    provider: claude\n' +
        `policy:\n  review: false\n  commit_per_task: ${commitPerTask}\n` +
        `isolation:\n  keep: false\n  dir: ${JSON.stringify(join(base, 'worktrees'))}\n`,
      'utf8',
    );
    writeFileSync(
      join(repo, 'kalfa.plan.json'),
      JSON.stringify({ version: 1, goal: 'write a file', tasks: [{ id: 'T1', title: 'write built.txt' }] }),
      'utf8',
    );
    gitIn(repo, 'add', '.');
    gitIn(repo, 'commit', '-q', '-m', 'seed');

    const script = join(bin, 'fake-claude.cjs');
    const result = JSON.stringify({ type: 'result', subtype: 'success', is_error: false, result: 'done', total_cost_usd: 0 });
    writeFileSync(
      script,
      `process.stdin.resume(); process.stdin.on('end', () => {
         require('fs').writeFileSync('built.txt', 'built\\n');
         process.stdout.write(${JSON.stringify(result + '\n')});
       });`,
      'utf8',
    );
    if (process.platform === 'win32') {
      writeFileSync(join(bin, 'claude.cmd'), `@"${process.execPath}" "${script}" %*\r\n`, 'utf8');
    } else {
      writeFileSync(join(bin, 'claude'), `#!/bin/sh\nexec "${process.execPath}" "${script}" "$@"\n`, 'utf8');
      chmodSync(join(bin, 'claude'), 0o755);
    }
    return { repo, bin };
  };

  /** `kalfa run` in `repo`, as an operator would start it. */
  const kalfaRun = (repo: string, bin: string): Promise<{ code: number | null; out: string }> =>
    new Promise((resolve) => {
      const child = spawn(process.execPath, ['--import', TSX, MAIN_TS, 'run'], {
        cwd: repo,
        env: { ...process.env, PATH: bin + delimiter + (process.env.PATH ?? '') },
        stdio: ['ignore', 'pipe', 'pipe'],
      });
      let out = '';
      child.stdout.setEncoding('utf8');
      child.stderr.setEncoding('utf8');
      child.stdout.on('data', (c: string) => (out += c));
      child.stderr.on('data', (c: string) => (out += c));
      const t = setTimeout(() => child.kill('SIGKILL'), 90_000);
      child.on('close', (code) => {
        clearTimeout(t);
        resolve({ code, out });
      });
    });

  it('removes a clean finished run worktree and keeps the run branch with its commit', async () => {
    const base = mkdtempSync(join(tmpdir(), 'kalfa-keep-false-'));
    try {
      const { repo, bin } = setup(base, true);
      const { code, out } = await kalfaRun(repo, bin);

      expect(code, out).toBe(0);
      expect(out).toContain('1 done');
      expect(out).not.toContain('kept the worktree');
      // Only the user's checkout is left as a worktree.
      expect(gitIn(repo, 'worktree', 'list', '--porcelain').match(/^worktree /gm)).toHaveLength(1);
      const branches = gitIn(repo, 'branch', '--format=%(refname:short)').split('\n');
      const runBranch = branches.find((b) => b.startsWith('kalfa/'));
      expect(runBranch, branches.join(', ')).toBeDefined();
      expect(gitIn(repo, 'log', '--format=%s', runBranch as string)).toMatch(/^T1:/m);
      expect(gitIn(repo, 'show', `${runBranch as string}:built.txt`)).toBe('built');
      // The user's checkout was never touched.
      expect(existsSync(join(repo, 'built.txt'))).toBe(false);
    } finally {
      rmSync(base, { recursive: true, force: true });
    }
  }, 120_000);

  it('keeps a run worktree that has uncommitted work, says so, and does not force it', async () => {
    const base = mkdtempSync(join(tmpdir(), 'kalfa-keep-false-dirty-'));
    try {
      const { repo, bin } = setup(base, false);
      const { code, out } = await kalfaRun(repo, bin);

      expect(code, out).toBe(0);
      expect(out).toContain('1 done');
      expect(out).toContain('kalfa: kept the worktree at');
      // Two worktrees: the user's checkout and the kept run worktree, whose
      // uncommitted file is still there.
      const listed = gitIn(repo, 'worktree', 'list', '--porcelain')
        .split('\n')
        .filter((l) => l.startsWith('worktree '))
        .map((l) => l.slice('worktree '.length));
      expect(listed).toHaveLength(2);
      // Found by its content, not its path: a tmpdir behind a symlink or a
      // short name would not prefix-match the path git reports.
      const kept = listed.find((p) => existsSync(join(p, 'built.txt')));
      expect(kept, listed.join(', ')).toBeDefined();
      expect(readFileSync(join(kept as string, 'built.txt'), 'utf8')).toBe('built\n');
    } finally {
      rmSync(base, { recursive: true, force: true });
    }
  }, 120_000);
});

describe('SPEC R6: README typos', () => {
  it("has no ''' where ' is meant", () => {
    expect(README).not.toContain("'''");
  });

  it('refers to No quality measurement as above the Development section, where it is', () => {
    const limitation = README.indexOf('- **No quality measurement.**');
    const reference = README.indexOf('*No quality measurement*');
    expect(limitation).toBeGreaterThanOrEqual(0);
    expect(reference).toBeGreaterThan(limitation);
    expect(README).toContain('*No quality measurement* above');
    expect(README).not.toContain('*No quality measurement* below');
  });
});

describe('SPEC R6: README describes the gate tree kill', () => {
  it('says a gate that times out has its whole process tree killed', () => {
    const text = README.replace(/\s+/g, ' ');
    expect(text).toContain('A gate that runs past its `timeout_ms`, or is interrupted by Ctrl-C, has its whole process tree killed');
  });
});

describe('SPEC R6: package contents', () => {
  it('ships only dist, README.md and LICENSE', () => {
    expect(PACKAGE.files).toEqual(['dist', 'README.md', 'LICENSE']);
  });

  it('has no main, because Kalfa is a CLI and dist/index.js does not exist', () => {
    expect(PACKAGE).not.toHaveProperty('main');
  });

  it('keeps the kalfa bin', () => {
    expect((PACKAGE.bin as Record<string, string>).kalfa).toBe('dist/cli/main.js');
  });
});

/**
 * docs/PANEL.md P6: the README documents `kalfa panel` and its security model,
 * and the agent skill tells agents to leave the panel to the human. The
 * numbers and names are taken from the panel's own constants and from the
 * real commander program, so the docs cannot drift from the code unnoticed.
 */
const standalonePanelOptions = (text: string): string[] =>
  [...text.matchAll(/`(--[a-z][^\s=`]*)[^`\n]*`/g)].map((m) => m[1]!);

/**
 * The standalone options a README attributes to `kalfa panel`, and those of
 * them the real commander `panel` command does not have.
 *
 * A standalone option is a backtick span that starts with the option, as in
 * "suggests `--port`". It belongs to `kalfa panel` in the lead of "The
 * panel", whose subject is the command itself, and in any paragraph, list
 * item or table row that names `kalfa panel`. Options of commands the panel
 * launches are written in the subsections after the lead (`--force`,
 * `--new`), and are not checked here.
 */
function standalonePanelOptionCheck(readme: string): { flags: string[]; unknown: string[] } {
  const panel = buildProgram().commands.find((c) => c.name() === 'panel');
  expect(panel).toBeDefined();
  const real = new Set(panel!.options.map((o) => o.long));
  const section = readmeSection('The panel', readme);
  const subsection = section.indexOf('\n### ');
  expect(subsection).toBeGreaterThan(0);
  const lead = section.slice(0, subsection);
  // Paragraphs, with each list item and each table row its own unit.
  const paragraphs = readme.split(/\r?\n[ \t]*\r?\n|\r?\n(?=[ \t]*(?:[-*]|\d+\.)\s)|\r?\n(?=[ \t]*\|)/).filter((p) =>
    p.includes('`kalfa panel'),
  );
  const flags = [lead, ...paragraphs].flatMap(standalonePanelOptions);
  return { flags, unknown: flags.filter((flag) => !real.has(flag)) };
}

describe('P6: the panel is documented', () => {
  const servers: PanelServer[] = [];

  afterEach(async () => {
    for (const server of servers.splice(0)) await server.close();
    await cleanup();
  });

  async function startPanel(cwd: string, spawner?: Spawner): Promise<PanelServer> {
    const server = createPanelServer({
      cwd,
      port: 0,
      cli: {
        execPath: process.execPath,
        execArgv: ['--import', pathToFileURL(createRequire(import.meta.url).resolve('tsx')).href],
        entry: fileURLToPath(new URL('../src/cli/main.ts', import.meta.url)),
      },
      ...(spawner ? { spawner } : {}),
    });
    servers.push(server);
    await server.listen();
    return server;
  }

  function postJob(server: PanelServer, body: unknown) {
    return raw(server.port, '/api/jobs', {
      method: 'POST',
      headers: { 'x-kalfa-token': server.token, 'content-type': 'application/json' },
      body: JSON.stringify(body),
    });
  }

  async function expectJobExit(server: PanelServer, job: JobView): Promise<void> {
    const stream = await raw(server.port, `/api/jobs/${job.id}/stream?token=${encodeURIComponent(server.token)}`);
    expect(stream.status).toBe(200);
    expect(stream.headers['content-type']).toContain('text/event-stream');
    const exit = stream.body.match(/^event: exit\r?\ndata: (.+)$/m);
    expect(exit, stream.body).not.toBeNull();
    expect(JSON.parse(exit![1]!), stream.body).toMatchObject({ status: 'exited', exitCode: 0 });
  }
  const COMMAND_TS = readFileSync(fileURLToPath(new URL('../src/panel/command.ts', import.meta.url)), 'utf8');
  const flat = (s: string): string => s.replace(/\s+/g, ' ');

  it('has a section "The panel" right after "Watching a run you are not sitting in front of"', () => {
    const watching = README.search(/^## Watching a run you are not sitting in front of\r?$/m);
    const panel = README.search(/^## The panel\r?$/m);
    expect(watching).toBeGreaterThanOrEqual(0);
    expect(panel).toBeGreaterThan(watching);
    const nextTopLevel = README.indexOf('\n## ', watching + 1);
    expect(nextTopLevel + 1).toBe(panel);
  });

  it('lists kalfa panel in the command table', () => {
    expect(README).toMatch(/^\| `kalfa panel \[--port <n>\]` \|/m);
  });

  it('states the security model and that closing the panel does not stop a run', () => {
    const section = flat(readmeSection('The panel'));
    expect(LOOPBACK).toBe('127.0.0.1');
    expect(section).toContain(`It listens on ${LOOPBACK} only.`);
    expect(section).toContain('It requires the per-launch token.');
    expect(section).toContain('It runs only allow-listed kalfa commands, without a shell.');
    expect(section).toContain('Closing the panel does not stop a run');
    expect(section).toContain('Ctrl-C closes the panel');
    expect(section).toContain(`The default port is ${DEFAULT_PANEL_PORT}.`);
    expect(section).toContain(`http://${LOOPBACK}:${DEFAULT_PANEL_PORT}/?token=<token>`);
    // What the command really prints, and what the code really does.
    expect(COMMAND_TS).toContain("write('Ctrl-C stops the panel. It does not stop a run.");
    expect(SECURITY_TS).toContain("export const LOOPBACK = '127.0.0.1';");
    expect(SECURITY_TS).toContain('randomBytes(32)');
    expect(section).toContain('256-bit token');
    expect(JOBS_TS).toContain('shell: false');
    expect(JOBS_TS).not.toContain('shell: true');
  });

  it('names what the panel leaves out, as the catalog excludes it', () => {
    const section = flat(readmeSection('The panel'));
    for (const e of EXCLUDED) {
      if (e.flag === '--interval') continue; // only meaningful with --watch
      expect(section).toContain(e.flag ? `\`${e.command} ${e.flag}\`` : `\`${e.command}\` itself`);
    }
  });

  it('only attributes flags to kalfa panel that the real panel command has', () => {
    const panel = buildProgram().commands.find((c) => c.name() === 'panel');
    expect(panel).toBeDefined();
    const real = new Set(panel!.options.map((o) => o.long));
    // Every `kalfa panel ...` span in backticks and every `kalfa panel ...`
    // line in a code block, up to the end of the span or a comment.
    const spans = [
      ...README.matchAll(/`(kalfa panel[^`\n]*)`/g),
      ...README.matchAll(/^(kalfa panel[^#\n]*)/gm),
    ].map((m) => m[1]!);
    const flags = spans.flatMap((s) => s.match(/--[a-z][a-z-]*/g) ?? []);
    expect(flags.length).toBeGreaterThan(0);
    expect(flags).toContain('--port');
    for (const flag of flags) expect(real.has(flag), `kalfa panel ${flag}`).toBe(true);
  });

  it('only attributes standalone options to kalfa panel that the real panel command has', () => {
    const { flags, unknown } = standalonePanelOptionCheck(README);
    expect(flags).toContain('--port');
    for (const flag of flags) expect(unknown.includes(flag), `kalfa panel ${flag}`).toBe(false);
  });

  it('the README standalone-option check rejects option names that only start with a real option', () => {
    const fixture = [
      '# kalfa',
      '',
      '## The panel',
      '',
      'The panel listens on `--port 0`, `--port=0` or `--port2`.',
      '',
      '### Jobs',
      '',
      'Commands it starts keep their own options, such as `--force`.',
      '',
      '## Elsewhere',
      '',
      'Start `kalfa panel` with `--port_foo`.',
      '',
    ].join('\n');
    const { flags, unknown } = standalonePanelOptionCheck(fixture);
    expect(flags).toEqual(['--port', '--port', '--port2', '--port_foo']);
    expect(unknown).toEqual(['--port2', '--port_foo']);
  });

  it('checks complete standalone option names before whitespace or equals', () => {
    const panel = buildProgram().commands.find((c) => c.name() === 'panel');
    expect(panel).toBeDefined();
    const real = new Set(panel!.options.map((o) => o.long));
    const flags = standalonePanelOptions('Try `--port 0`, `--port=0`, `--port2`, or `--port_foo`.');
    expect(flags.map((flag) => real.has(flag))).toEqual([true, true, false, false]);
  });

  it('says the panel has no file editor, documents both detached log paths, and explains command file effects', () => {
    const section = flat(readmeSection('The panel'));
    // The old wording claimed nothing the panel does touches any file, which
    // is false for commands it starts: `init --force` is in the catalog.
    expect(section).not.toContain('Nothing in the panel edits the plan, the configuration or any other file.');
    expect(section).not.toMatch(/will not do:[^.]*\bedit anything\b/);
    expect(findCommand('init')?.options.some((o) => o.id === 'force')).toBe(true);
    expect(findCommand('plan')?.options.some((o) => o.id === 'out')).toBe(true);
    expect(section).toContain('The panel has no file editor');
    expect(section).toContain('The panel server itself writes only detached job logs, under `.kalfa/panel/`.');
    // The job API tests verify the detached log paths for run and autopilot.
    expect(section).toContain('`.kalfa/panel/run-<timestamp>.log`');
    expect(section).toContain('`.kalfa/panel/auto-<timestamp>.log`');
    expect(section).toContain('A command started from the panel keeps its normal file effects');
    expect(section).toContain('`init --force` overwrites the configuration and plan files');
  });

  it('limits the leading-dash rule to string option values, as buildArgv does, and passes a goal after --', () => {
    const section = flat(readmeSection('The panel'));
    expect(section).not.toContain('and any value that starts with `-`');
    expect(section).toContain('any string option value that starts with `-`');
    expect(section).toContain('A `spec` or `plan` goal is not held to that rule');
    expect(section).toContain('passed as a single argument after `--`');
    // What the code really does.
    expect(() => buildArgv('plan', { out: '-x.json' })).toThrow(ArgvError);
    expect(buildArgv('spec', { goal: '-leading dash goal' })).toEqual(['spec', '--', '-leading dash goal']);
    expect(buildArgv('plan', { goal: '--force' }).slice(-2)).toEqual(['--', '--force']);
  });

  it('describes the Origin check as the server applies it: when present, either loopback name at the bound port', () => {
    const section = flat(readmeSection('The panel'));
    expect(section).toContain('`Origin` is checked when the request has one');
    expect(section).toContain('`http://127.0.0.1:<port>` or `http://localhost:<port>`');
    expect(section).toContain('A request without an `Origin` header');
    expect(section).toContain('an API request still needs the token');
    // What the code really does.
    expect(originAllowed(undefined, 4517)).toBe(true);
    expect(originAllowed(`http://${LOOPBACK}:4517`, 4517)).toBe(true);
    expect(originAllowed('http://localhost:4517', 4517)).toBe(true);
    expect(originAllowed('http://localhost:4518', 4517)).toBe(false);
    expect(originAllowed('http://evil.example', 4517)).toBe(false);
    expect(section).toContain("The `Origin` must also name the same host as the request's `Host`");
    // Bound to the request's Host, as the server calls it.
    expect(originAllowed(`http://${LOOPBACK}:4517`, 4517, `${LOOPBACK}:4517`)).toBe(true);
    expect(originAllowed('http://localhost:4517', 4517, 'localhost:4517')).toBe(true);
    expect(originAllowed('http://localhost:4517', 4517, `${LOOPBACK}:4517`)).toBe(false);
    expect(originAllowed(`http://${LOOPBACK}:4517`, 4517, 'localhost:4517')).toBe(false);
  });

  it('applies the documented file, argument and admission rules through the panel API', async () => {
    const cwd = gitRepo();
    const originalConfig = '# existing configuration\n';
    const originalPlan = '{"goal":"existing plan"}\n';
    const config = put(cwd, 'kalfa.yaml', originalConfig);
    const plan = put(cwd, 'kalfa.plan.json', originalPlan);
    const spawner = vi.fn<Spawner>((command, args, options) => {
      // Run init for real. Interview commands only need to reach the spawn boundary.
      if (args.includes('init')) return spawn(command, args, options);
      return spawn(process.execPath, ['-e', ''], options);
    });
    const server = await startPanel(cwd, spawner);
    const token = { 'x-kalfa-token': server.token };

    const forceInit = { command: 'init', values: { force: true } };
    const unconfirmed = await postJob(server, forceInit);
    expect(unconfirmed.status).toBe(409);
    expect(spawner).not.toHaveBeenCalled();
    expect(readFileSync(config, 'utf8')).toBe(originalConfig);
    expect(readFileSync(plan, 'utf8')).toBe(originalPlan);

    const init = await postJob(server, { ...forceInit, confirm: true });
    expect(init.status).toBe(201);
    await expectJobExit(server, JSON.parse(init.body).job as JobView);
    expect(ConfigSchema.safeParse(parseYaml(readFileSync(config, 'utf8'))).success).toBe(true);
    expect(readFileSync(plan, 'utf8')).toBe(EXAMPLE_PLAN);

    spawner.mockClear();
    const invalid = await postJob(server, { command: 'plan', values: { out: '-x.json', goal: 'write a plan' } });
    expect(invalid.status).toBe(400);
    expect(JSON.parse(invalid.body)).toMatchObject({ error: { code: 'invalid_value' } });
    expect(spawner).not.toHaveBeenCalled();

    for (const [command, goal] of [['spec', '-leading dash goal'], ['plan', '--force']]) {
      spawner.mockClear();
      const started = await postJob(server, { command, values: { goal } });
      expect(started.status).toBe(201);
      expect(spawner).toHaveBeenCalledTimes(1);
      expect(spawner.mock.calls[0]![1].slice(-3)).toEqual([command, '--', goal]);
      await expectJobExit(server, JSON.parse(started.body).job as JobView);
    }

    const { port } = server;
    const localhost = `localhost:${port}`;
    const loopback = `${LOOPBACK}:${port}`;
    const status = async (headers: Record<string, string>, path = '/api/commands') =>
      (await raw(port, path, { headers })).status;
    expect(await status(token)).toBe(200);
    expect(await status({})).toBe(401);
    expect(await status({ 'x-kalfa-token': 'wrong' })).toBe(401);
    expect(await status({}, `/api/commands?token=${encodeURIComponent(server.token)}`)).toBe(401);
    expect(await status({ ...token, origin: `http://${loopback}` })).toBe(200);
    expect(await status({ origin: `http://${loopback}` })).toBe(401);
    expect(await status({ ...token, host: localhost, origin: `http://${localhost}` })).toBe(200);
    expect(await status({ ...token, origin: `http://${localhost}` })).toBe(403);
    expect(await status({ ...token, host: localhost, origin: `http://${loopback}` })).toBe(403);
    expect(await status({ ...token, origin: 'http://localhost:0' })).toBe(403);
    expect(await status({ ...token, origin: 'http://other.example' })).toBe(403);
  });

  it('names the panel limits under Known limitations, with the real job history caps', () => {
    const limits = flat(readmeSection('Known limitations'));
    expect(limits).toContain("The panel's only access control is its token.");
    expect(limits).toContain('The panel is for a single user.');
    expect(limits).toContain('The panel is not for exposure on a network.');
    expect(limits).toContain("The panel's job history is in memory.");
    expect(limits).toContain(`It keeps the last ${MAX_FINISHED_JOBS} finished jobs`);
    expect(MAX_OUTPUT_BYTES % (1024 * 1024)).toBe(0);
    expect(limits).toContain(`at most ${MAX_OUTPUT_BYTES / (1024 * 1024)} MB of output`);
  });

  it('tells the agent the panel is for the human and to keep using the CLI', () => {
    const skill = flat(AGENT_SKILL);
    expect(skill).toContain('kalfa panel');
    expect(skill).toContain('It exists for the human.');
    expect(skill).toContain('Keep using the CLI yourself');
    expect(skill).toContain('do not start the panel for your own use or drive it over HTTP');
  });
});

/**
 * docs/QUEUE.md Q4: the README documents the planner setting, the goal queue
 * and `kalfa gc`, and Known limitations no longer says nothing prunes.
 */
describe('Q4: the planner, the queue and gc are documented', () => {
  const flat = (s: string): string => s.replace(/\s+/g, ' ');

  it('documents agents.planner under Configuration, with its failure message and the codex sandbox', () => {
    expect(README).toContain('agents.planner');
    const config = flat(readmeSection('Configuration'));
    expect(config).toContain('### The planner: `agents.planner`');
    expect(config).toContain('`planner unavailable: <provider>: <message>`');
    expect(config).toContain('a codex planner always runs with `sandbox: read-only`');
    expect(config).toContain('at most 40 turns and 15 minutes per call');
  });

  it('has a section "Leaving a list of goals overnight" right after the autopilot section', () => {
    expect(README).toMatch(/^## Leaving a list of goals overnight\r?$/m);
    const autopilot = README.search(/^## Autopilot: leaving it overnight\r?$/m);
    const queue = README.search(/^## Leaving a list of goals overnight\r?$/m);
    expect(autopilot).toBeGreaterThanOrEqual(0);
    expect(README.indexOf('\n## ', autopilot + 1)).toBe(queue - 1);
    const section = flat(readmeSection('Leaving a list of goals overnight'));
    for (const text of [
      'kalfa.queue.json', '`kalfa: plan goal <id>`', '--max-goals <n>', '--max-cost <usd>',
      'kalfa auto --queue --resume', '.kalfa/queue/<queueId>.json', '.kalfa/queue/<queueId>/REPORT.md',
      'event `queue_end`', '**Queue** view', 'The queue file you have checked out is never edited.',
    ]) expect(section).toContain(text);
  });

  it('has a kalfa gc section right before Known limitations, and Known limitations says what gc does not do', () => {
    expect(README).toContain('kalfa gc');
    const gc = README.search(/^## `kalfa gc`\r?$/m);
    const limits = README.search(/^## Known limitations\r?$/m);
    expect(gc).toBeGreaterThanOrEqual(0);
    expect(README.indexOf('\n## ', gc + 1)).toBe(limits - 1);
    const section = flat(readmeSection('`kalfa gc`'));
    for (const text of ['--keep <n>', '--older-than <days>', '--artifacts', '--yes', '--json', 'nothing deleted; pass --yes to remove',
      'isolation.gc', 'auto: false', 'Branches: nothing in gc runs `git branch`']) expect(section).toContain(text);

    expect(README).not.toContain('Worktrees are never pruned');
    expect(README).not.toContain('Artifacts are never pruned');
    const known = flat(readmeSection('Known limitations'));
    expect(known).toContain('It never deletes a branch');
    expect(known).toContain('`state.json`, which gc never deletes');
    expect(known).toContain('it runs on its own only when `isolation.gc.auto` is true');
  });

  it('has command-table rows for the queue commands and kalfa gc', () => {
    expect(README).toMatch(/^\| `kalfa queue add "<goal>" \[--spec <path>\]` \|/m);
    expect(README).toMatch(/^\| `kalfa queue list \[--json\]` \|/m);
    expect(README).toMatch(/^\| `kalfa queue remove <id>` \|/m);
    expect(README).toMatch(/^\| `kalfa queue skip <id>` \|/m);
    expect(README).toMatch(/^\| `kalfa gc[ `]/m);
  });

  it('says --max-rounds and --fix-severity are not saved with a queue, as --resume refuses them and the queue state has no field for them', () => {
    const auto = buildProgram().commands.find((c) => c.name() === 'auto');
    const resume = auto?.options.find((o) => o.long === '--resume') as unknown as { conflictsWith: string[] } | undefined;
    expect(resume?.conflictsWith).toEqual(expect.arrayContaining(['maxRounds', 'fixSeverity']));
    const saved = Object.keys(QueueStateSchema.shape);
    expect(saved).toEqual(expect.arrayContaining(['maxGoals', 'maxCostUsd']));
    for (const key of saved) expect(key).not.toMatch(/round|severity/i);

    const section = flat(readmeSection('Leaving a list of goals overnight'));
    expect(section).not.toContain("`--max-rounds` and `--fix-severity` apply to every goal's chain. ");
    expect(section).toContain('given on the command line they are not saved with the queue, so goals started after `--resume` use the `kalfa.yaml` values');
  });

  it("limits the autonomy contract's gc promise to run worktrees git still lists, as gc deletes an unlisted one without a dirty check", () => {
    const readme = flat(README);
    expect(readme).not.toContain('but never a run worktree with uncommitted changes');
    expect(readme).toContain('but never a run worktree git still lists that has uncommitted changes, never a branch');
  });
});
