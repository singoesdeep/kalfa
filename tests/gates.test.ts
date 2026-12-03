import { describe, expect, it } from 'vitest';
import { copyFileSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { blockingFailures, gatesForTask, runGate, runGates, trimOutput } from '../src/gates/gates.js';
import { GateSchema } from '../src/config/schema.js';

const gate = (over: Record<string, unknown>) =>
  GateSchema.parse({ name: 'g', run: 'echo hi', ...over });

describe('trimOutput', () => {
  it('keeps short output untouched', () => {
    expect(trimOutput('  hello  ', 100)).toBe('hello');
  });

  it('keeps the tail, where compilers put the errors', () => {
    const text = `${'a'.repeat(200)}THE ERROR`;
    const trimmed = trimOutput(text, 20);
    expect(trimmed).toContain('THE ERROR');
    expect(trimmed).toContain('characters trimmed');
    expect(trimmed.startsWith('a'.repeat(20))).toBe(false);
  });
});

describe('runGates', () => {
  it('runs gates in order and reports success', async () => {
    const results = await runGates(
      [gate({ name: 'first', run: 'echo one' }), gate({ name: 'second', run: 'echo two' })],
      process.cwd(),
    );
    expect(results.map((r) => [r.name, r.ok])).toEqual([
      ['first', true],
      ['second', true],
    ]);
    expect(results[0]?.output).toContain('one');
  });

  it('skips later gates after a required failure, to avoid cascade noise', async () => {
    const results = await runGates(
      [
        gate({ name: 'typecheck', run: 'exit 3' }),
        gate({ name: 'test', run: 'echo should-not-run' }),
      ],
      process.cwd(),
    );
    expect(results[0]?.ok).toBe(false);
    expect(results[0]?.exitCode).toBe(3);
    expect(results[1]?.skipped).toBe(true);
    expect(results[1]?.output).toBe('');
  });

  it('continues past a non-required failure', async () => {
    const results = await runGates(
      [
        gate({ name: 'lint', run: 'exit 1', required: false }),
        gate({ name: 'test', run: 'echo ran' }),
      ],
      process.cwd(),
    );
    expect(results[1]?.skipped).toBeUndefined();
    expect(results[1]?.ok).toBe(true);
  });

  it('captures stderr, since that is where failures usually speak', async () => {
    const results = await runGates([gate({ name: 'g', run: 'echo boom 1>&2; exit 1' })], process.cwd());
    expect(results[0]?.output).toContain('boom');
  });
});

/**
 * SPEC R1. The gate runs under a shell, and `&& echo after` keeps the shell
 * from exec'ing node in its place on POSIX, so node is a grandchild holding
 * the pipes — the shape that made a 1s timeout take 15s on Windows. It prints
 * its own pid so the test can check it died, and clean it up if it did not.
 */
describe('runGate kills the whole tree', () => {
  const hang = 'node -e "console.log(process.pid);setTimeout(()=>{},30000)" && echo after';

  const pidIn = (output: string): number | undefined => {
    const m = /^(\d+)\s*$/m.exec(output);
    return m ? Number(m[1]) : undefined;
  };
  const alive = (pid: number): boolean => {
    try {
      process.kill(pid, 0);
      return true;
    } catch {
      return false;
    }
  };
  const settleDeath = async (pid: number): Promise<boolean> => {
    for (let i = 0; i < 50 && alive(pid); i += 1) await new Promise((r) => setTimeout(r, 100));
    return !alive(pid);
  };
  const cleanup = (pid: number | undefined): void => {
    if (pid === undefined || !alive(pid)) return;
    try {
      process.kill(pid, 'SIGKILL');
    } catch {
      // already gone
    }
  };

  it('returns soon after timeout_ms even though a grandchild holds the pipes', async () => {
    const started = Date.now();
    const result = await runGate(gate({ name: 'hang', run: hang, timeout_ms: 500 }), process.cwd());
    const elapsed = Date.now() - started;
    const pid = pidIn(result.output);
    try {
      expect(result.ok).toBe(false);
      expect(result.output).toContain('Gate "hang" timed out after 500ms.');
      expect(elapsed).toBeLessThan(10_000);
      // Under a loaded runner node may not have printed its pid in 500ms;
      // the bound above is the regression, the death check is a bonus.
      if (pid !== undefined) expect(await settleDeath(pid)).toBe(true);
    } finally {
      cleanup(pid);
    }
  }, 40_000);

  it('returns soon after an abort, the same way', async () => {
    const controller = new AbortController();
    const started = Date.now();
    // Abort once node has started and printed its pid, so the kill always
    // has a grandchild to reach.
    let seen = '';
    const result = await runGate(
      gate({ name: 'hang', run: hang, timeout_ms: 60_000 }),
      process.cwd(),
      controller.signal,
      {
        onOutput: (_g, _s, chunk) => {
          seen += chunk;
          if (pidIn(seen) !== undefined) controller.abort();
        },
      },
    );
    const elapsed = Date.now() - started;
    const pid = pidIn(result.output);
    try {
      expect(result.ok).toBe(false);
      expect(elapsed).toBeLessThan(10_000);
      expect(pid).toBeDefined();
      expect(await settleDeath(pid as number)).toBe(true);
    } finally {
      cleanup(pid);
    }
  }, 40_000);
});

describe('blockingFailures', () => {
  it('ignores failures from non-required gates', () => {
    const gates = [gate({ name: 'lint', required: false }), gate({ name: 'test' })];
    const failures = blockingFailures(
      [
        { name: 'lint', ok: false, exitCode: 1, output: 'x', durationMs: 1 },
        { name: 'test', ok: false, exitCode: 1, output: 'y', durationMs: 1 },
      ],
      gates,
    );
    expect(failures.map((f) => f.name)).toEqual(['test']);
  });

  it('ignores gates that never ran', () => {
    const gates = [gate({ name: 'test' })];
    const failures = blockingFailures(
      [{ name: 'test', ok: false, exitCode: -1, output: '', durationMs: 0, skipped: true }],
      gates,
    );
    expect(failures).toHaveLength(0);
  });
});

describe('gatesForTask', () => {
  it('returns all gates when the task names none', () => {
    const all = [gate({ name: 'a' }), gate({ name: 'b' })];
    expect(gatesForTask(all)).toHaveLength(2);
  });

  it('selects named gates in config order, not the order named', () => {
    const all = [gate({ name: 'a' }), gate({ name: 'b' }), gate({ name: 'c' })];
    expect(gatesForTask(all, ['c', 'a']).map((g) => g.name)).toEqual(['a', 'c']);
  });
});

/**
 * SPEC R4. The gate writes the bytes of a multi-byte character in two writes
 * with a pause between, so they arrive as two chunks; decoding each chunk on
 * its own turned both halves into U+FFFD.
 */
describe('runGate: a multi-byte character split across chunks', () => {
  it('arrives intact in the output and onOutput', async () => {
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-gate-utf8-'));
    try {
      const path = join(dir, 'split.cjs');
      writeFileSync(
        path,
        `const euro = Buffer.from('\u20ac', 'utf8');
         process.stdout.write(Buffer.concat([Buffer.from('a'), euro.subarray(0, 1)]));
         setTimeout(() => process.stdout.write(Buffer.concat([euro.subarray(1), Buffer.from('z')])), 300);`,
        'utf8',
      );
      let seen = '';
      const result = await runGate(gate({ name: 'utf8', run: `node "${path}"` }), dir, undefined, {
        onOutput: (_g, _s, chunk) => {
          seen += chunk;
        },
      });

      expect(result.ok).toBe(true);
      expect(result.output).toBe('a€z');
      expect(seen).toBe('a€z');
      expect(result.output).not.toContain('�');
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 30_000);
});

/**
 * Review finding 20261203-124337:R1:1. On Windows the gate's timeout kills
 * through `taskkill`; when that cannot start (ENOENT) or exits nonzero, the
 * shell used to stay alive, `exit` never fired, and the gate never settled.
 * PATH is pointed at a directory with no real `taskkill`, and the gate
 * command names node by absolute path so it still starts.
 */
describe.skipIf(process.platform !== 'win32')('runGate on Windows when taskkill fails', () => {
  const node = `"${process.execPath}"`;
  const hang = `${node} -e "console.log(process.pid);setTimeout(()=>{},30000)" && echo after`;

  const withPath = async <T>(dir: string, fn: () => Promise<T>): Promise<T> => {
    const saved = process.env.PATH;
    process.env.PATH = dir;
    try {
      return await fn();
    } finally {
      process.env.PATH = saved;
    }
  };
  const reap = (output: string): void => {
    const m = /^(\d+)\s*$/m.exec(output);
    if (!m) return;
    try {
      process.kill(Number(m[1]), 'SIGKILL');
    } catch {
      // already gone
    }
  };
  const timesOut = async (dir: string): Promise<void> => {
    const started = Date.now();
    const result = await withPath(dir, () =>
      runGate(gate({ name: 'hang', run: hang, timeout_ms: 500 }), process.cwd()),
    );
    try {
      expect(result.ok).toBe(false);
      expect(result.output).toContain('Gate "hang" timed out after 500ms.');
      expect(Date.now() - started).toBeLessThan(10_000);
    } finally {
      reap(result.output);
    }
  };

  it('still returns after timeout_ms when taskkill cannot be spawned', async () => {
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-notaskkill-'));
    try {
      await timesOut(dir);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 40_000);

  it('still returns after timeout_ms when taskkill exits nonzero', async () => {
    // A copy of node named taskkill.exe: it treats `/PID` as a script path,
    // fails to load it, and exits 1 without touching the tree.
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-badtaskkill-'));
    try {
      copyFileSync(process.execPath, join(dir, 'taskkill.exe'));
      await timesOut(dir);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 40_000);
});
