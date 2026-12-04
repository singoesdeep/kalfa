import { describe, expect, it } from 'vitest';
import { spawn, spawnSync } from 'node:child_process';
import { copyFileSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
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
 * Whether `pid` is still running. `process.kill(pid, 0)` also succeeds for a
 * zombie, which has stopped and released its pipes but waits for its parent
 * to reap it: a descendant reparented to a slow or non-reaping PID 1 (a
 * container's init) stays one. On Linux the state field of /proc/<pid>/stat
 * tells the two apart (review finding 20261203-124337:R1:5).
 */
const alive = (pid: number): boolean => {
  try {
    process.kill(pid, 0);
  } catch {
    return false;
  }
  if (process.platform !== 'linux') return true;
  try {
    const stat = readFileSync(`/proc/${pid}/stat`, 'utf8');
    // The command name is in parentheses and may itself hold ") ".
    const state = stat.slice(stat.lastIndexOf(')') + 2).charAt(0);
    // Only an observed Z or X counts as terminated.
    return state !== 'Z' && state !== 'X';
  } catch {
    // An unreadable /proc entry is no evidence of death: probe again and
    // count the process alive unless the probe shows it has disappeared.
    try {
      process.kill(pid, 0);
      return true;
    } catch (err) {
      return (err as NodeJS.ErrnoException).code !== 'ESRCH';
    }
  }
};

/** Waits up to five seconds for `pid` to stop running. */
const settleDeath = async (pid: number): Promise<boolean> => {
  for (let i = 0; i < 50 && alive(pid); i += 1) await new Promise((r) => setTimeout(r, 100));
  return !alive(pid);
};

/**
 * Review finding 20261203-124337:R1:5, on the real tree-kill path. A
 * separate node process runs `runGate` and aborts it once the hanging node
 * has printed its pid; `killTree` SIGKILLs that node, then the shell. The
 * shell has exec'd into `sleep`, which never reaps, and the node harness runs
 * under a python child subreaper (prctl PR_SET_CHILD_SUBREAPER), so the killed
 * node is reparented to python, which waits only for the harness, and stays a
 * zombie. That is the slow, non-reaping PID 1 case, made deterministic: the
 * zombie lasts until the test closes the harness's stdin, and python then
 * reaps it before exiting. `settleDeath`, the assertion the tree-kill tests
 * make, must count it as dead; with `process.kill(pid, 0)` alone it timed out.
 */
const hasPython3 = ((): boolean => {
  if (process.platform !== 'linux') return false;
  try {
    return spawnSync('python3', ['-c', 'import ctypes'], { stdio: 'ignore' }).status === 0;
  } catch {
    return false;
  }
})();

describe.skipIf(!hasPython3)('runGate tree kill leaving a zombie descendant', () => {
  it('counts the killed, unreaped descendant as dead in the death assertion', async () => {
    const node = `"${process.execPath}"`;
    const run = `${node} -e "console.log(process.pid);setTimeout(()=>{},30000)" & exec sleep 30`;
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-zombie-'));
    const script = [
      `import { runGate } from ${JSON.stringify(pathToFileURL(join(process.cwd(), 'src', 'gates', 'gates.ts')).href)};`,
      `const g = { name: 'z', run: ${JSON.stringify(run)}, timeout_ms: 30000, required: true, max_output_chars: 4000 };`,
      `const ac = new AbortController();`,
      `let seen = '';`,
      `const r = await runGate(g, process.cwd(), ac.signal, { onOutput: (_g, _s, c) => { seen += c; if (/^\\d+\\s*$/m.test(seen)) ac.abort(); } });`,
      `console.log(JSON.stringify(r));`,
      // Stay alive, and so keep the zombie unreaped, until the test says so.
      `process.stdin.resume();`,
      `process.stdin.on('end', () => process.exit(0));`,
    ].join('\n');
    const scriptPath = join(dir, 'run.mts');
    writeFileSync(scriptPath, script);
    // Python stays the subreaper and the Node harness's parent, so the killed
    // node is parked on Python, which waits only for the harness and leaves
    // it a zombie meanwhile. Once the harness exits, Python reaps every
    // adopted descendant itself: a container's non-reaping PID 1 would never
    // reap it (review finding 20261203-134720:F1.9:1).
    const subreaper = [
      'import ctypes, os, sys',
      'if ctypes.CDLL(None, use_errno=True).prctl(36, 1, 0, 0, 0) != 0: sys.exit(97)',
      'harness = os.fork()',
      'if harness == 0:',
      '    os.execv(sys.argv[1], sys.argv[1:])',
      '_, status = os.waitpid(harness, 0)',
      'while True:',
      '    try:',
      '        os.waitpid(-1, 0)',
      '    except ChildProcessError:',
      '        break',
      'sys.exit(os.waitstatus_to_exitcode(status))',
    ].join('\n');
    const harness = spawn('python3', ['-c', subreaper, process.execPath, '--import', 'tsx', scriptPath], {
      cwd: process.cwd(),
      stdio: ['pipe', 'pipe', 'pipe'],
    });
    const harnessExit = new Promise<number | null>((resolve) => harness.on('exit', (code) => resolve(code)));
    let out = '';
    harness.stdout.setEncoding('utf8');
    harness.stderr.setEncoding('utf8');
    harness.stderr.on('data', (c: string) => (out += c));
    let pid: number | undefined;
    let harnessCode: number | null = null;
    try {
      const result = await new Promise<{ ok: boolean; output: string } | undefined>((resolve) => {
        const t = setTimeout(() => resolve(undefined), 30_000);
        harness.stdout.on('data', (c: string) => {
          out += c;
          const line = out.split('\n').find((l) => l.startsWith('{') && l.endsWith('}'));
          if (line) {
            clearTimeout(t);
            resolve(JSON.parse(line) as { ok: boolean; output: string });
          }
        });
        harness.on('exit', () => {
          clearTimeout(t);
          resolve(undefined);
        });
      });
      expect(result, out).toBeDefined();
      expect(result?.ok).toBe(false);
      const m = /^(\d+)\s*$/m.exec(result?.output ?? '');
      expect(m).not.toBeNull();
      pid = Number((m as RegExpExecArray)[1]);

      // The fixture holds: killed, a zombie, parked on the harness, and still
      // reachable by signal 0, which is what fooled the old check.
      const stat = readFileSync(`/proc/${pid}/stat`, 'utf8');
      const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
      expect(fields[0]).toBe('Z');
      expect(Number(fields[1])).toBe(harness.pid);
      expect(() => process.kill(pid as number, 0)).not.toThrow();

      // The tree-kill tests' descendant-death assertion.
      expect(await settleDeath(pid)).toBe(true);
    } finally {
      // Ending the Node harness lets Python reap the zombie, then exit.
      harness.stdin.end();
      const backstop = setTimeout(() => harness.kill('SIGKILL'), 10_000);
      harnessCode = await harnessExit;
      clearTimeout(backstop);
      rmSync(dir, { recursive: true, force: true });
    }
    // After the cleanup, so a failure above is not masked by one here.
    expect(harnessCode, out).toBe(0);
    // Reaped by the test's own subreaper, not left to PID 1: the pid is gone
    // from the process table before the test completes.
    expect(existsSync(`/proc/${pid as number}`)).toBe(false);
  }, 60_000);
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

/**
 * Review finding 20261203-124337:R1:3. The abort handler started a tree kill
 * without recording the cancellation, so a gate that exited 0 before the kill
 * reached it (always, with an already-aborted signal, whose listener never
 * fires; usually, when the abort lands as the gate's last output arrives)
 * was reported as passing.
 */
describe('runGate after an abort', () => {
  it('does not pass a gate whose signal was already aborted', async () => {
    const controller = new AbortController();
    controller.abort();
    const result = await runGate(gate({ name: 'late', run: 'echo ok' }), process.cwd(), controller.signal);
    expect(result.ok).toBe(false);
    expect(result.output).toContain('Gate "late" was aborted.');
  });

  it('does not pass a gate that exits 0 after the abort but before the kill reaches it', async () => {
    const controller = new AbortController();
    const result = await runGate(gate({ name: 'quick', run: 'echo ready' }), process.cwd(), controller.signal, {
      onOutput: () => controller.abort(),
    });
    expect(result.ok).toBe(false);
    expect(result.output).toContain('Gate "quick" was aborted.');
  });

  /**
   * Review finding 20261203-134720:F1.4:1. Above, the kill can land before
   * the shell exits, and then the exit code alone fails the gate. Here the
   * abort is held until the shell has certainly exited 0: the gate's process
   * hands its pipes to a detached grandchild and exits; the grandchild waits
   * for it to be gone, then prints `late`, and only that aborts. The kill
   * finds nothing left to kill, so the shell's real exit code 0 reaches
   * `runGate`, and only the cancellation can fail the gate.
   */
  it('fails a gate aborted after its shell already exited 0, keeping exit code 0', async () => {
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-late-abort-'));
    const grandchild =
      `const parent = Number(process.argv[1]);` +
      `console.log(process.pid);` +
      `const gone = () => { try { process.kill(parent, 0); return false; } catch { return true; } };` +
      `const poll = setInterval(() => { if (gone()) { clearInterval(poll);` +
      ` setTimeout(() => console.log('late'), 300); } }, 25);` +
      `setTimeout(() => {}, 60000);`;
    const path = join(dir, 'handoff.cjs');
    writeFileSync(
      path,
      `const { spawn } = require('child_process');
       spawn(process.execPath, ['-e', ${JSON.stringify(grandchild)}, String(process.pid)],
         { stdio: 'inherit', detached: true }).unref();
       process.exit(0);`,
      'utf8',
    );
    const controller = new AbortController();
    let stdout = '';
    let pid: number | undefined;
    try {
      const result = await runGate(
        gate({ name: 'late', run: `node "${path}"`, timeout_ms: 30_000 }),
        process.cwd(),
        controller.signal,
        {
          onOutput: (_g, stream, chunk) => {
            if (stream !== 'stdout') return;
            stdout += chunk;
            const m = /^(\d+)\r?\n/m.exec(stdout);
            if (m) pid = Number(m[1]);
            if (/^late\r?\n/m.test(stdout)) controller.abort();
          },
        },
      );
      expect(controller.signal.aborted).toBe(true);
      expect(result.exitCode).toBe(0);
      expect(result.ok).toBe(false);
      expect(result.output).toContain('Gate "late" was aborted.');
    } finally {
      if (pid !== undefined) {
        try {
          process.kill(pid, 'SIGKILL');
        } catch {
          // already gone
        }
      }
      rmSync(dir, { recursive: true, force: true });
    }
  }, 40_000);
});

/**
 * Review finding 20261203-124337:R1:2. When a descendant survives the shell
 * and keeps stdout/stderr open, the drain timer settles the gate, but the
 * pipes stayed open and kept the Kalfa process alive until the survivor
 * ended. A separate node process runs the real `runGate` and must exit well
 * before its survivor does.
 */
describe('runGate with a descendant that outlives the shell', () => {
  it('releases the pipes so the calling process can exit', async () => {
    const { spawn } = await import('node:child_process');
    const node = `"${process.execPath}"`;
    const survivor = `${node} -e "console.log(process.pid);setTimeout(()=>{},60000)"`;
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-survivor-'));
    // POSIX: the shell backgrounds the survivor and exits 0. Windows: there
    // is no taskkill on PATH, so only the shell is killed at the timeout and
    // its grandchild keeps the pipes (see ADR 0020).
    const run = process.platform === 'win32' ? survivor : `${survivor} &`;
    const script = [
      `import { runGate } from ${JSON.stringify(pathToFileURL(join(process.cwd(), 'src', 'gates', 'gates.ts')).href)};`,
      `const g = { name: 's', run: ${JSON.stringify(run)}, timeout_ms: 1500, required: true, max_output_chars: 4000 };`,
      `runGate(g, process.cwd()).then((r) => console.log(JSON.stringify(r)));`,
    ].join('\n');
    const scriptPath = join(dir, 'run.mts');
    writeFileSync(scriptPath, script);
    const env = { ...process.env, ...(process.platform === 'win32' ? { PATH: dir } : {}) };
    const started = Date.now();
    const child = spawn(process.execPath, ['--import', 'tsx', scriptPath], {
      cwd: process.cwd(),
      env,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let out = '';
    child.stdout.setEncoding('utf8');
    child.stdout.on('data', (c: string) => (out += c));
    child.stderr.setEncoding('utf8');
    child.stderr.on('data', (c: string) => (out += c));
    // A complete JSON line on stdout: `exit` can be emitted before the last
    // stdout chunk is delivered (review finding 20261203-134720:F1.4:2), so
    // the result is waited for on its own, not read at `exit`.
    const resultLine = (): string | undefined =>
      out
        .split('\n')
        .slice(0, -1)
        .map((l) => l.trim())
        .find((l) => l.startsWith('{') && l.endsWith('}'));
    let onData: (() => void) | undefined;
    const lineArrived = new Promise<void>((resolve) => {
      onData = () => {
        if (resultLine() !== undefined) resolve();
      };
      child.stdout.on('data', onData);
    });
    // Only `exit`: this process's own pipes are shared with the survivor.
    // `elapsed` is taken here, when the process ended.
    const exited = await new Promise<number | null>((resolve) => {
      const t = setTimeout(() => resolve(null), 40_000);
      child.on('exit', (code) => {
        clearTimeout(t);
        resolve(code);
      });
    });
    const elapsed = Date.now() - started;
    let lineDeadline: NodeJS.Timeout | undefined;
    if (exited !== null) {
      await Promise.race([
        lineArrived,
        new Promise<void>((resolve) => {
          lineDeadline = setTimeout(resolve, 10_000);
          onData?.();
        }),
      ]);
    }
    if (lineDeadline) clearTimeout(lineDeadline);
    const line = resultLine();
    const result = line ? (JSON.parse(line) as { output: string }) : undefined;
    const pid = result ? /^(\d+)\s*$/m.exec(result.output) : null;
    try {
      expect(out).toContain('"name":"s"');
      // The survivor's pid, so it is reaped below rather than left running.
      expect(pid).not.toBeNull();
      expect(exited).toBe(0);
      expect(elapsed).toBeLessThan(20_000);
    } finally {
      if (exited === null) child.kill('SIGKILL');
      if (pid) {
        try {
          process.kill(Number(pid[1]), 'SIGKILL');
        } catch {
          // already gone
        }
      }
      rmSync(dir, { recursive: true, force: true });
    }
  }, 60_000);
});

/**
 * Review finding 20261203-124337:R1:4. The tree-kill tests above kill the
 * whole tree, which closes the pipes, so a close-only settlement passes them.
 * Here the shell is gone while a test-owned descendant still holds the pipes,
 * and only the `exit` + bounded drain path can settle the gate: it must
 * return while that descendant is still running. POSIX: the shell
 * backgrounds it and exits 0 on its own, long before timeout_ms. Windows:
 * with no `taskkill` on PATH, only the shell is killed at timeout_ms and its
 * grandchild keeps the pipes (ADR 0020).
 */
describe('runGate when the shell exits but a descendant keeps the pipes', () => {
  it('returns through the drain before the descendant exits', async () => {
    const node = `"${process.execPath}"`;
    const survivor = `${node} -e "console.log(process.pid);setTimeout(()=>{},60000)"`;
    const win = process.platform === 'win32';
    const run = win ? survivor : `${survivor} &`;
    const timeoutMs = win ? 1_000 : 30_000;
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-drain-'));
    const saved = process.env.PATH;
    if (win) process.env.PATH = dir;
    let pid: number | undefined;
    let seen = '';
    let deadline: NodeJS.Timeout | undefined;
    const started = Date.now();
    try {
      // Raced against our own deadline: without the drain, runGate would not
      // settle until the survivor ends, and the cleanup below must still run.
      const result = await Promise.race([
        runGate(gate({ name: 'drain', run, timeout_ms: timeoutMs }), process.cwd(), undefined, {
          onOutput: (_g, stream, chunk) => {
            // stdout only, and only a whole newline-terminated record: a
            // digit prefix still waiting for the rest of its chunk is not a
            // pid, and SIGKILLing it below could hit an unrelated process
            // (review finding 20261203-134720:F1.9:2).
            if (stream !== 'stdout' || pid !== undefined) return;
            seen += chunk;
            const m = /^(\d+)\r?\n/m.exec(seen);
            if (m) pid = Number(m[1]);
          },
        }),
        new Promise<'deadline'>((resolve) => {
          deadline = setTimeout(() => resolve('deadline'), 20_000);
        }),
      ]);
      const elapsed = Date.now() - started;
      process.env.PATH = saved;

      expect(result).not.toBe('deadline');
      expect(pid).toBeDefined();
      // The descendant still runs, so the pipes never closed: the gate
      // settled on `exit` plus the drain, not on `close`.
      expect(alive(pid as number)).toBe(true);
      expect(elapsed).toBeLessThan(timeoutMs + 15_000);
      if (result !== 'deadline' && !win) {
        expect(result.ok).toBe(true);
        expect(result.output).not.toContain('timed out');
        expect(elapsed).toBeLessThan(timeoutMs);
      }
    } finally {
      process.env.PATH = saved;
      if (deadline) clearTimeout(deadline);
      if (pid !== undefined) {
        try {
          process.kill(pid, 'SIGKILL');
        } catch {
          // already gone
        }
      }
      rmSync(dir, { recursive: true, force: true });
    }
  }, 40_000);
});
