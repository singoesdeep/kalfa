import { spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AgentInvoker } from '../src/agents/provider.js';
import { buildProgram } from '../src/cli/program.js';
import { QueueFileError, nextGoalId, queueLockPath, readQueue, writeQueue } from '../src/queue/file.js';
import { QUEUE_FILE, QueueSchema, type Queue } from '../src/queue/schema.js';

let cwd: string;
let previousExit: typeof process.exitCode;
let out = '';
let err = '';

async function cli(...args: string[]): Promise<typeof process.exitCode> {
  out = '';
  err = '';
  process.exitCode = undefined;
  await buildProgram().exitOverride().parseAsync(args, { from: 'user' });
  return process.exitCode;
}

const file = (): string => join(cwd, QUEUE_FILE);
const bytes = (): Buffer => readFileSync(file());

beforeEach(() => {
  previousExit = process.exitCode;
  // A plain temp directory: deliberately not a git repository.
  cwd = realpathSync.native(mkdtempSync(join(tmpdir(), 'kalfa-queue-')));
  vi.spyOn(process, 'cwd').mockReturnValue(cwd);
  vi.spyOn(process.stdout, 'write').mockImplementation((chunk) => { out += String(chunk); return true; });
  vi.spyOn(process.stderr, 'write').mockImplementation((chunk) => { err += String(chunk); return true; });
  // No queue command may call an agent.
  vi.spyOn(AgentInvoker.prototype, 'invoke').mockImplementation(() => {
    throw new Error('a queue command invoked an agent');
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  process.exitCode = previousExit;
  rmSync(cwd, { recursive: true, force: true });
});

describe('QueueSchema', () => {
  const goal = { id: 'G1', goal: 'Do it', status: 'pending' };
  const ok = (goals: unknown[]): boolean => QueueSchema.safeParse({ version: 1, goals }).success;

  it('accepts a minimal and a fully recorded queue', () => {
    expect(ok([])).toBe(true);
    expect(ok([goal, {
      id: 'G12', goal: 'Next', spec: 'docs/GC.md', status: 'failed', chainId: 'c', finalBranch: 'kalfa/x',
      endReason: 'error', costUsd: 0, startedAt: 'a', finishedAt: 'b', reason: 'plan invalid',
    }])).toBe(true);
  });

  it('rejects bad ids, duplicate ids, unknown statuses and unknown keys', () => {
    for (const id of ['G0', 'G01', 'g1', '1', 'G', 'G1a']) expect(ok([{ ...goal, id }])).toBe(false);
    expect(ok([goal, { ...goal, goal: 'again' }])).toBe(false);
    expect(ok([{ ...goal, status: 'paused' }])).toBe(false);
    expect(ok([{ ...goal, extra: true }])).toBe(false);
    expect(QueueSchema.safeParse({ version: 2, goals: [] }).success).toBe(false);
  });

  it('rejects a failed goal without a reason, an empty goal, a negative cost', () => {
    expect(ok([{ ...goal, status: 'failed' }])).toBe(false);
    expect(ok([{ ...goal, goal: '' }])).toBe(false);
    expect(ok([{ ...goal, costUsd: -1 }])).toBe(false);
  });

  it('rejects a spec that is empty, absolute or climbs out with ..', () => {
    for (const spec of ['', '/etc/passwd', 'C:\\x.md', '\\\\server\\share\\x.md', '../x.md', 'docs/../../x.md', 'docs\\..\\x.md']) {
      expect(ok([{ ...goal, spec }])).toBe(false);
    }
    expect(ok([{ ...goal, spec: 'docs/..x.md' }])).toBe(true);
  });
});

describe('queue file', () => {
  it('reads a missing file as an empty queue and numbers goals from G1', () => {
    const empty = readQueue(cwd);
    expect(empty).toEqual({ version: 1, goals: [] });
    expect(nextGoalId(empty)).toBe('G1');
    expect(nextGoalId({ version: 1, goals: [{ id: 'G7', goal: 'x', status: 'done' }, { id: 'G3', goal: 'y', status: 'pending' }] })).toBe('G8');
  });

  it('writes two-space JSON with a trailing newline and leaves no temp file', () => {
    const queue: Queue = { version: 1, goals: [{ id: 'G1', goal: 'x', status: 'pending' }] };
    writeQueue(cwd, queue);
    expect(readFileSync(file(), 'utf8')).toBe(`${JSON.stringify(queue, null, 2)}\n`);
    expect(readQueue(cwd)).toEqual(queue);
    expect(readFileSync(file(), 'utf8').includes('\n  "version": 1')).toBe(true);
    expect(existsSync(`${file()}.${process.pid}.tmp`)).toBe(false);
  });

  it('throws QueueFileError naming the path and every problem', () => {
    writeFileSync(file(), JSON.stringify({ version: 1, goals: [{ id: 'X', goal: 'x', status: 'paused' }] }));
    let error: unknown;
    try { readQueue(cwd); } catch (e) { error = e; }
    expect(error).toBeInstanceOf(QueueFileError);
    const message = (error as Error).message;
    expect(message).toContain(file());
    expect(message).toMatch(/^goals\.0\.id: /m);
    expect(message).toMatch(/^goals\.0\.status: /m);
  });
});

describe('kalfa queue', () => {
  it('lists its four subcommands in --help', async () => {
    // Subcommands made before the root's exitOverride() do not inherit it, so
    // commander exits after printing the help: stand in for that exit.
    vi.spyOn(process, 'exit').mockImplementation((code) => { throw new Error(`exit ${String(code)}`); });
    await expect(cli('queue', '--help')).rejects.toThrow('exit 0');
    for (const sub of ['add', 'list', 'remove', 'skip']) expect(out).toMatch(new RegExp(`^ {2}${sub}\\b`, 'm'));
    const queue = buildProgram().commands.find((c) => c.name() === 'queue')!;
    for (const sub of queue.commands) expect(sub.description()).not.toBe('');
  });

  it('add, list, remove and skip round-trip the file outside a git repository', async () => {
    expect(existsSync(join(cwd, '.git'))).toBe(false);
    mkdirSync(join(cwd, 'docs'));
    writeFileSync(join(cwd, 'docs', 'GC.md'), '# gc\n');

    expect(await cli('queue', 'add', 'Add kalfa gc', '--spec', 'docs/GC.md')).toBeUndefined();
    expect(out).toBe('G1\n');
    expect(await cli('queue', 'add', 'Second goal')).toBeUndefined();
    expect(out).toBe('G2\n');
    expect(await cli('queue', 'add', 'Third goal')).toBeUndefined();
    expect(out).toBe('G3\n');
    expect(readQueue(cwd).goals).toEqual([
      { id: 'G1', goal: 'Add kalfa gc', spec: 'docs/GC.md', status: 'pending' },
      { id: 'G2', goal: 'Second goal', status: 'pending' },
      { id: 'G3', goal: 'Third goal', status: 'pending' },
    ]);

    expect(await cli('queue', 'skip', 'G2')).toBeUndefined();
    expect(await cli('queue', 'remove', 'G3')).toBeUndefined();
    expect(readQueue(cwd).goals.map((g) => [g.id, g.status])).toEqual([['G1', 'pending'], ['G2', 'skipped']]);

    // The next id follows the highest one in the file, so it is unique even
    // though the removed G3 is given out again.
    expect(await cli('queue', 'add', 'Fourth goal')).toBeUndefined();
    expect(out).toBe('G3\n');
    const ids = readQueue(cwd).goals.map((g) => g.id);
    expect(new Set(ids).size).toBe(ids.length);

    expect(await cli('queue', 'list')).toBeUndefined();
    const lines = out.trimEnd().split('\n');
    expect(lines).toHaveLength(3);
    expect(lines[0]).toBe('G1  pending  Add kalfa gc  [spec: docs/GC.md]');
    expect(lines[1]).toBe('G2  skipped  Second goal');
    expect(existsSync(join(cwd, '.git'))).toBe(false);
  });

  it('list shows chain, branch and cost when present, and --json matches the file', async () => {
    writeQueue(cwd, {
      version: 1,
      goals: [{ id: 'G1', goal: 'Built', status: 'done', chainId: '20261207-1', finalBranch: 'kalfa/x', costUsd: 1.5, endReason: 'converged' }],
    });
    expect(await cli('queue', 'list')).toBeUndefined();
    expect(out).toBe('G1  done  Built  chain 20261207-1  branch kalfa/x  $1.50\n');
    expect(await cli('queue', 'list', '--json')).toBeUndefined();
    expect(JSON.parse(out)).toEqual(JSON.parse(readFileSync(file(), 'utf8')));
  });

  it('refuses a --spec that is not an existing file in the checkout', async () => {
    mkdirSync(join(cwd, 'docs'));
    for (const spec of ['docs/MISSING.md', 'docs', '../outside.md', join(cwd, 'docs')]) {
      expect(await cli('queue', 'add', 'goal', '--spec', spec)).toBe(1);
      expect(err).toContain(`--spec ${spec}`);
    }
    expect(existsSync(file())).toBe(false);
  });

  it('refuses to remove or skip a goal that is not pending, leaving the file byte-identical', async () => {
    writeQueue(cwd, {
      version: 1,
      goals: [
        { id: 'G1', goal: 'a', status: 'running' },
        { id: 'G2', goal: 'b', status: 'failed', reason: 'invalid plan' },
        { id: 'G3', goal: 'c', status: 'skipped' },
      ],
    });
    const before = bytes();
    for (const [id, status] of [['G1', 'running'], ['G2', 'failed'], ['G3', 'skipped']] as const) {
      expect(await cli('queue', 'remove', id)).toBe(1);
      expect(err).toContain(`goal ${id} is ${status}; only a pending goal can be removed`);
      expect(await cli('queue', 'skip', id)).toBe(1);
      expect(err).toContain(`goal ${id} is ${status}; only a pending goal can be removed`);
    }
    expect(bytes().equals(before)).toBe(true);
  });

  it('refuses an unknown id naming it, leaving the file byte-identical', async () => {
    writeQueue(cwd, { version: 1, goals: [{ id: 'G1', goal: 'a', status: 'pending' }] });
    const before = bytes();
    for (const sub of ['remove', 'skip']) {
      expect(await cli('queue', sub, 'G9')).toBe(1);
      expect(err).toContain('G9');
    }
    expect(bytes().equals(before)).toBe(true);
  });

  describe('queue lock', () => {
    let holder: ChildProcess | undefined;
    afterEach(() => {
      holder?.kill();
      holder = undefined;
    });

    it('add, remove and skip wait for an edit another live process holds, then give up leaving the file byte-identical', async () => {
      writeQueue(cwd, { version: 1, goals: [{ id: 'G1', goal: 'a', status: 'pending' }] });
      const before = bytes();
      holder = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });
      mkdirSync(join(cwd, '.kalfa'), { recursive: true });
      writeFileSync(queueLockPath(cwd), `${holder.pid}\n`);
      // Each wait for the lock jumps the clock a second, so the 10s timeout passes at once.
      let clock = Date.now();
      vi.spyOn(Date, 'now').mockImplementation(() => (clock += 1000));
      for (const args of [['add', 'new goal'], ['remove', 'G1'], ['skip', 'G1']]) {
        expect(await cli('queue', ...args)).toBe(1);
        expect(err).toContain('the queue is locked by another kalfa queue command');
        expect(err).toContain(`pid ${holder.pid}`);
        expect(bytes().equals(before)).toBe(true);
      }
      expect(existsSync(queueLockPath(cwd))).toBe(true);
    });

    it('add reads the queue only once the holder of the lock has written and released it, so no edit is lost', async () => {
      mkdirSync(join(cwd, '.kalfa'), { recursive: true });
      const theirs = `${JSON.stringify({ version: 1, goals: [{ id: 'G1', goal: 'theirs', status: 'pending' }] }, null, 2)}\n`;
      // Another edit in progress: it holds the lock, writes its queue after a pause, then releases.
      holder = spawn(process.execPath, ['-e', [
        'const fs = require("node:fs");',
        'const [queue, lock, text] = process.argv.slice(1);',
        'setTimeout(() => { fs.writeFileSync(queue, text); fs.rmSync(lock); }, 300);',
      ].join('\n'), file(), queueLockPath(cwd), theirs], { stdio: 'ignore' });
      writeFileSync(queueLockPath(cwd), `${holder.pid}\n`);
      expect(await cli('queue', 'add', 'mine')).toBeUndefined();
      expect(out).toBe('G2\n');
      expect(readQueue(cwd).goals).toEqual([
        { id: 'G1', goal: 'theirs', status: 'pending' },
        { id: 'G2', goal: 'mine', status: 'pending' },
      ]);
      expect(existsSync(queueLockPath(cwd))).toBe(false);
    });

    it('takes over a lock left by a process that is gone, and releases it after the edit', async () => {
      const gone = spawnSync(process.execPath, ['-e', '']).pid!;
      mkdirSync(join(cwd, '.kalfa'), { recursive: true });
      writeFileSync(queueLockPath(cwd), `${gone}\n`);
      expect(await cli('queue', 'add', 'goal')).toBeUndefined();
      expect(out).toBe('G1\n');
      expect(existsSync(queueLockPath(cwd))).toBe(false);
      expect(await cli('queue', 'skip', 'G1')).toBeUndefined();
      expect(readQueue(cwd).goals).toEqual([{ id: 'G1', goal: 'goal', status: 'skipped' }]);
      expect(existsSync(queueLockPath(cwd))).toBe(false);
    });
  });

  it('refuses a --spec with a Windows drive letter as not repository-relative, in the CLI and the schema', async () => {
    writeFileSync(join(cwd, 'spec.md'), '# spec\n');
    for (const spec of ['D:spec.md', 'c:spec.md']) {
      expect(await cli('queue', 'add', 'goal', '--spec', spec)).toBe(1);
      expect(err).toContain(`--spec ${spec}: must be a repository-relative path`);
      expect(QueueSchema.safeParse({ version: 1, goals: [{ id: 'G1', goal: 'g', spec, status: 'pending' }] }).success).toBe(false);
    }
    expect(existsSync(file())).toBe(false);
  });

  it('refuses a --spec reached through a link that leads outside the checkout', async () => {
    const outside = realpathSync.native(mkdtempSync(join(tmpdir(), 'kalfa-queue-outside-')));
    try {
      writeFileSync(join(outside, 'SECRET.md'), 'secret\n');
      symlinkSync(outside, join(cwd, 'docs'), 'junction');
      expect(statSync(join(cwd, 'docs', 'SECRET.md')).isFile()).toBe(true);
      expect(await cli('queue', 'add', 'goal', '--spec', 'docs/SECRET.md')).toBe(1);
      expect(err).toContain('--spec docs/SECRET.md: leads outside the checkout');
      expect(existsSync(file())).toBe(false);
    } finally {
      rmSync(join(cwd, 'docs'), { recursive: false, force: true });
      rmSync(outside, { recursive: true, force: true });
    }
  });

  it('list prints a goal with line breaks on one line, escaped, and --json keeps the original text', async () => {
    const goal = 'First line\nsecond line\r\nthird fourth';
    expect(await cli('queue', 'add', goal)).toBeUndefined();
    expect(await cli('queue', 'add', 'Plain goal')).toBeUndefined();
    expect(await cli('queue', 'list')).toBeUndefined();
    expect(out).toBe('G1  pending  First line\\nsecond line\\r\\nthird\\u2028fourth\nG2  pending  Plain goal\n');
    expect(await cli('queue', 'list', '--json')).toBeUndefined();
    expect(JSON.parse(out).goals[0].goal).toBe(goal);
  });

  it('refuses a cost that overflows to infinity, leaving the file byte-identical', async () => {
    // Valid JSON text: JSON.parse reads 1e309 as Infinity, which JSON.stringify would write back as null.
    writeFileSync(file(), '{ "version": 1, "goals": [ { "id": "G1", "goal": "a", "status": "done", "costUsd": 1e309 } ] }\n');
    const before = bytes();
    for (const args of [['add', 'new goal'], ['list'], ['list', '--json'], ['remove', 'G1'], ['skip', 'G1']]) {
      expect(await cli('queue', ...args)).toBe(1);
      expect(err).toContain(file());
      expect(err).toMatch(/goals\.0\.costUsd: /);
      expect(out).toBe('');
      expect(bytes().equals(before)).toBe(true);
    }
  });

  it('add appends after a goal id above Number.MAX_SAFE_INTEGER', async () => {
    writeQueue(cwd, { version: 1, goals: [{ id: 'G9007199254740992', goal: 'a', status: 'pending' }] });
    expect(await cli('queue', 'add', 'next goal')).toBeUndefined();
    expect(out).toBe('G9007199254740993\n');
    expect(readQueue(cwd).goals.map((goal) => goal.id)).toEqual(['G9007199254740992', 'G9007199254740993']);
    expect(nextGoalId({ version: 1, goals: [
      { id: 'G99999999999999999999', goal: 'a', status: 'done' },
      { id: 'G100000000000000000001', goal: 'b', status: 'pending' },
    ] })).toBe('G100000000000000000002');
  });

  it.each([
    ['bad JSON', '{ "version": 1, "goals": [ ', /is not valid JSON/],
    ['an unknown status', `${JSON.stringify({ version: 1, goals: [{ id: 'G1', goal: 'a', status: 'paused' }] })}\n`, /goals\.0\.status: /],
  ])('refuses a malformed file (%s) with its path and never rewrites it', async (_, content, problem) => {
    writeFileSync(file(), content);
    const before = bytes();
    for (const args of [['add', 'new goal'], ['list'], ['list', '--json'], ['remove', 'G1'], ['skip', 'G1']]) {
      expect(await cli('queue', ...args)).toBe(1);
      expect(err).toContain(file());
      expect(err).toMatch(problem);
      expect(bytes().equals(before)).toBe(true);
    }
  });
});
