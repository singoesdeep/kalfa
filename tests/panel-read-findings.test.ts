import { afterEach, describe, expect, it, vi } from 'vitest';
import { appendFileSync, mkdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { request, type IncomingMessage } from 'node:http';
import { join } from 'node:path';
import { ArtifactStore } from '../src/state/artifacts.js';
import { isProcessAlive } from '../src/state/lock.js';
import { cleanup, fabricate, panel, put, temp, PLAN, RUN_ID } from './panel-repo.js';

const journalOpenFailure = vi.hoisted(() => ({ path: '', count: 0 }));
vi.mock('node:fs', async (importOriginal) => {
  const fs = await importOriginal<typeof import('node:fs')>();
  return {
    ...fs,
    openSync: (...args: Parameters<typeof fs.openSync>) => {
      if (journalOpenFailure.path && args[0] === journalOpenFailure.path) {
        journalOpenFailure.path = '';
        journalOpenFailure.count += 1;
        throw Object.assign(new Error('journal disappeared before open'), { code: 'ENOENT' });
      }
      return fs.openSync(...args);
    },
  };
});

/**
 * Regression tests for the review findings of run 20261204-171053 against the
 * panel read API (P2), each through HTTP on the real routes.
 */

afterEach(cleanup);

const line = (event: Record<string, unknown>): string => `${JSON.stringify(event)}\n`;

function setActivePlan(cwd: string, path: string): void {
  const file = join(cwd, '.kalfa', 'state.json');
  const state = JSON.parse(readFileSync(file, 'utf8')) as Record<string, unknown>;
  state['activePlan'] = { path, revision: 1 };
  writeFileSync(file, JSON.stringify(state, null, 2));
}

/** Open an SSE stream and collect what arrives. */
function stream(port: number, path: string): Promise<{ res: IncomingMessage; waitFor(pattern: RegExp): Promise<string>; close(): void }> {
  return new Promise((resolve, reject) => {
    const req = request({ host: '127.0.0.1', port, path, headers: { host: `127.0.0.1:${port}` }, agent: false }, (res) => {
      let received = '';
      const waiters: Array<() => void> = [];
      res.setEncoding('utf8');
      res.on('data', (chunk: string) => {
        received += chunk;
        for (const w of waiters.splice(0)) w();
      });
      res.on('error', () => undefined);
      resolve({
        res,
        close: () => req.destroy(),
        waitFor: (pattern) =>
          new Promise((ok, fail) => {
            const timer = setTimeout(() => fail(new Error(`timed out waiting for ${pattern}; got:\n${received}`)), 5000);
            const check = (): void => {
              if (pattern.test(received)) {
                clearTimeout(timer);
                ok(received);
              } else waiters.push(check);
            };
            check();
          }),
      });
    });
    req.on('error', reject);
    req.end();
  });
}

describe('artifact allow-list follows the artifact writers (20261204-171053:P2:1, P2:8)', () => {
  it('lists and serves only lane setup log paths inside an attempt', async () => {
    const { cwd } = fabricate();
    const store = new ArtifactStore(cwd, RUN_ID, undefined, '.kalfa');
    const attempt = 'artifacts/R2/1/setup';
    const allowed = ['setup-1.stdout.log', 'setup-12.stderr.log'];
    const stray = ['notes.stdout.log', 'nested/setup-1.stdout.log', 'setup-0.stderr.log', 'setup-01.stdout.log'];
    for (const name of allowed) {
      const sink = store.sink('R2', 1, `setup/${name}`);
      sink.write(`${name}\n`);
      sink.close();
    }
    for (const name of stray) put(cwd, `.kalfa/runs/${RUN_ID}/${attempt}/${name}`, 'stray\n');
    const p = await panel(cwd);

    const detail = await p.get(`/api/runs/${RUN_ID}`);
    expect(detail.status).toBe(200);
    const task = detail.body.tasks.find((t: { id: string }) => t.id === 'R2');
    const listed = task.attempts[0].files.map((f: { path: string }) => f.path);
    expect.soft(listed.filter((path: string) => path.startsWith(`${attempt}/`)).sort()).toEqual(
      allowed.map((name) => `${attempt}/${name}`).sort(),
    );

    for (const name of [...allowed, ...stray]) {
      const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=${encodeURIComponent(`${attempt}/${name}`)}`);
      if (allowed.includes(name)) {
        expect(res.status, name).toBe(200);
        expect(res.body.text, name).toBe(`${name}\n`);
      } else {
        expect.soft(res.status, name).toBe(404);
      }
    }
  });

  it('neither lists nor serves a stray file inside an attempt that no writer produces', async () => {
    const { cwd } = fabricate();
    const store = new ArtifactStore(cwd, RUN_ID, undefined, '.kalfa');
    store.write('R2', 1, 'review.second.raw.txt', 'second opinion\n');
    store.write('R2', 1, 'landing.conflict.txt', 'conflict\n');
    const gate = store.sink('R2', 1, 'landing-gates/build.stderr.log');
    gate.write('built\n');
    gate.close();
    const run = `.kalfa/runs/${RUN_ID}`;
    put(cwd, `${run}/artifacts/R2/1/notes.txt`, 'SECRET=stray\n');
    put(cwd, `${run}/artifacts/R2/1/sub/dropped.log`, 'SECRET=nested\n');
    put(cwd, `${run}/artifacts/R2/1/gates/notes.txt`, 'SECRET=gate-folder\n');
    const p = await panel(cwd);

    for (const rel of ['artifacts/R2/1/notes.txt', 'artifacts/R2/1/sub/dropped.log', 'artifacts/R2/1/gates/notes.txt']) {
      const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=${encodeURIComponent(rel)}`);
      expect(res.status, rel).toBe(404);
      expect(res.text, rel).not.toContain('SECRET');
    }

    const detail = (await p.get(`/api/runs/${RUN_ID}`)).body;
    const r2 = detail.tasks.find((t: { id: string }) => t.id === 'R2');
    const listed = r2.attempts[0].files.map((f: { path: string }) => f.path);
    expect(listed).toEqual(
      expect.arrayContaining([
        'artifacts/R2/1/review.second.raw.txt',
        'artifacts/R2/1/landing.conflict.txt',
        'artifacts/R2/1/landing-gates/build.stderr.log',
        'artifacts/R2/1/diff.patch',
      ]),
    );
    expect(listed.some((path: string) => /notes\.txt|dropped/.test(path))).toBe(false);
    expect(JSON.stringify(detail)).not.toContain('SECRET');
    expect((await p.get(`/api/runs/${RUN_ID}/artifact?path=${encodeURIComponent('artifacts/R2/1/landing-gates/build.stderr.log')}`)).status).toBe(200);
  });

  it('applies the writer layout to the canonical path too: a writer-named path that resolves to a stray file is 404', async () => {
    const { cwd } = fabricate();
    const attempt = join(cwd, '.kalfa', 'runs', RUN_ID, 'artifacts', 'R1', '1');
    put(attempt, 'sub/x.stdout.log', 'SECRET=behind-a-junction\n');
    mkdirSync(attempt, { recursive: true });
    // A junction needs no privilege on Windows; on POSIX the type is ignored.
    symlinkSync(join(attempt, 'sub'), join(attempt, 'gates'), 'junction');
    const p = await panel(cwd);
    const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=${encodeURIComponent('artifacts/R1/1/gates/x.stdout.log')}`);
    expect(res.status).toBe(404);
    expect(res.text).not.toContain('SECRET');
  });

  it('lists and serves the artifacts of a task whose id starts with a dot', async () => {
    const { cwd } = fabricate();
    const store = new ArtifactStore(cwd, RUN_ID, undefined, '.kalfa');
    store.write('.hidden', 1, 'diff.patch', 'diff --git a/x b/x\n');
    const sink = store.sink('.hidden', 1, 'gates/typecheck.stdout.log');
    sink.write('ok\n');
    sink.close();
    const p = await panel(cwd);

    const detail = (await p.get(`/api/runs/${RUN_ID}`)).body;
    const task = detail.tasks.find((t: { id: string }) => t.id === '.hidden');
    expect(task).toBeDefined();
    expect(task.attempts).toHaveLength(1);
    expect(task.attempts[0].files.map((f: { path: string }) => f.path).sort()).toEqual([
      'artifacts/.hidden/1/diff.patch',
      'artifacts/.hidden/1/gates/typecheck.stdout.log',
    ]);

    const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=${encodeURIComponent('artifacts/.hidden/1/diff.patch')}`);
    expect(res.status).toBe(200);
    expect(res.body.text).toBe('diff --git a/x b/x\n');
    // A dot-file inside that task's attempt is still refused.
    put(cwd, `.kalfa/runs/${RUN_ID}/artifacts/.hidden/1/.env`, 'SECRET=1\n');
    expect((await p.get(`/api/runs/${RUN_ID}/artifact?path=${encodeURIComponent('artifacts/.hidden/1/.env')}`)).status).toBe(404);
  });
});

describe("overview's active revision is confined to its run directory (20261204-171053:P2:2)", () => {
  it('does not load a revision the state points at outside the run directory', async () => {
    const { cwd } = fabricate();
    const outside = put(temp('kalfa-panel-outside-'), 'plan.rev-1.json', JSON.stringify({ ...PLAN, goal: 'Outside goal' }));
    setActivePlan(cwd, outside);
    const p = await panel(cwd);
    const res = await p.get('/api/overview');
    expect(res.status).toBe(200);
    expect(res.body.plan.problem).toMatch(/not a plan revision/);
    expect(res.text).not.toContain('Outside goal');

    setActivePlan(cwd, 'kalfa.plan.json');
    const plain = await p.get('/api/overview');
    expect(plain.body.plan.problem).toMatch(/not a plan revision/);
  });

  it('answers plan: null for a missing revision, a problem for a malformed one, and the plan for a good one', async () => {
    const { cwd } = fabricate();
    const rel = `.kalfa/runs/${RUN_ID}/plan.rev-1.json`;
    setActivePlan(cwd, rel);
    const p = await panel(cwd);

    const missing = await p.get('/api/overview');
    expect(missing.status).toBe(200);
    expect(missing.body.plan).toBeNull();

    put(cwd, rel, '{ not json');
    const malformed = await p.get('/api/overview');
    expect(malformed.status).toBe(200);
    expect(malformed.body.plan.problem).toMatch(/not valid JSON/);

    put(cwd, rel, JSON.stringify({ ...PLAN, goal: 'Revised goal' }));
    const good = await p.get('/api/overview');
    expect(good.body.plan.goal).toBe('Revised goal');
    expect(good.body.plan.path).toBe(rel);

    // The state survives its run directory: the revision is missing, not refused.
    rmSync(join(cwd, '.kalfa', 'runs', RUN_ID), { recursive: true, force: true });
    const gone = await p.get('/api/overview');
    expect(gone.status).toBe(200);
    expect(gone.body.plan).toBeNull();
  });
});

describe('overview tells a malformed lock from an absent one (20261204-171053:P2:3)', () => {
  it('reports a lock that is not JSON, or lacks a pid, as a problem without quoting it; no lock is null', async () => {
    const { cwd } = fabricate();
    const lock = join(cwd, '.kalfa', 'run.lock');
    writeFileSync(lock, '{"pid": 12, "command": "kalfa run --secret-flag"');
    const p = await panel(cwd, { isAlive: () => true });

    const corrupt = await p.get('/api/overview');
    expect(corrupt.status).toBe(200);
    expect(corrupt.body.lock).toEqual({ problem: 'the run lock exists but is not a valid lock' });
    expect(corrupt.text).not.toContain('secret-flag');
    // Liveness still treats a corrupt lock as no lock.
    expect(corrupt.body.live).toBe(false);

    writeFileSync(lock, JSON.stringify({ runId: RUN_ID, startedAt: 'x', command: 'kalfa run --secret-flag' }));
    const noPid = await p.get('/api/overview');
    expect(noPid.body.lock).toEqual({ problem: 'the run lock exists but is not a valid lock' });
    expect(noPid.text).not.toContain('secret-flag');

    rmSync(lock);
    expect((await p.get('/api/overview')).body.lock).toBeNull();
  });
});

describe('overview validates the lock shape (20261205-001619:F1.5:3)', () => {
  it.each([
    { name: 'a missing command', pid: process.pid, command: undefined, live: true },
    { name: 'a non-string command', pid: process.pid, command: 42, live: true },
    { name: 'a fractional pid', pid: 1.5, command: 'kalfa run', live: false },
    { name: 'a zero pid', pid: 0, command: 'kalfa run', live: false },
    { name: 'a negative pid', pid: -1, command: 'kalfa run', live: false },
  ])('reports a lock with $name as a problem', async ({ pid, command, live }) => {
    const { cwd } = fabricate();
    put(cwd, '.kalfa/run.lock', JSON.stringify({ pid, runId: RUN_ID, startedAt: '2026-12-01T12:28:08.421Z', command }));
    const p = await panel(cwd, { isAlive: isProcessAlive });

    const overview = await p.get('/api/overview');
    expect(overview.status).toBe(200);
    expect(overview.body.lock).toEqual({ problem: 'the run lock exists but is not a valid lock' });
    expect(overview.body.live).toBe(live);
  });
});

describe('the journal reports lines that are not JSON (20261204-171053:P2:4)', () => {
  it('counts a malformed complete line as a problem, still returns the next event, and holds back an unfinished line', async () => {
    const { cwd, journal } = fabricate();
    appendFileSync(journal, '{"at": "broken\n');
    appendFileSync(journal, line({ at: '2026-12-01T12:31:00.000Z', runId: RUN_ID, type: 'task_done', taskId: 'R1', attempt: 1, commit: '0123456789ab' }));
    // Half-written, as a run appending right now leaves it: not a problem yet.
    appendFileSync(journal, '{"at": "2026-12-01T12:32:00.000Z", "runId"');
    const p = await panel(cwd);

    const res = await p.get('/api/journal');
    expect(res.status).toBe(200);
    expect(res.body.problem).toBe('1 journal entry is not a valid event and was skipped');
    expect(res.body.events.map((e: { seq: number }) => e.seq)).toEqual([3, 4, 5]);
    expect(res.body.events[2].description).toBe('R1/1 DONE 01234567');
  });
});

describe('the journal stream renumbers when the journal shrinks (20261204-171053:P2:5)', () => {
  it('sends ids that match GET /api/journal after the file is truncated and rewritten', async () => {
    const { cwd, journal } = fabricate();
    const p = await panel(cwd, { pollMs: 20 });
    const client = await stream(p.port, `/api/journal/stream?token=${encodeURIComponent(p.server.token)}`);
    await client.waitFor(/: open/);

    writeFileSync(journal, line({ at: '2026-12-02T00:00:00.000Z', runId: RUN_ID, type: 'task_blocked', taskId: 'R1', attempt: 3, reason: 'after rotation' }));
    const got = await client.waitFor(/after rotation/);
    const history = (await p.get('/api/journal')).body;
    expect(history.events).toHaveLength(1);
    expect(history.events[0].seq).toBe(1);
    expect(got.slice(got.indexOf('id: '))).toMatch(/^id: 1\nevent: journal\n/);
    client.close();
  });

  it('sends ids matching history after the first poll of a shrunken journal fails to open it', async () => {
    const { cwd, journal } = fabricate();
    const p = await panel(cwd, { pollMs: 20 });
    const client = await stream(p.port, `/api/journal/stream?token=${encodeURIComponent(p.server.token)}`);
    try {
      await client.waitFor(/: open/);

      writeFileSync(journal, line({ at: '2026-12-02T00:00:00.000Z', runId: RUN_ID, type: 'task_blocked', taskId: 'R1', attempt: 3, reason: 'after failed poll' }));
      journalOpenFailure.path = journal;
      const got = await client.waitFor(/after failed poll/);

      expect(journalOpenFailure.count).toBe(1);
      const history = (await p.get('/api/journal')).body;
      expect(history.events).toHaveLength(1);
      expect(history.events[0].seq).toBe(1);
      expect(got.slice(got.indexOf('id: '))).toMatch(/^id: 1\nevent: journal\n/);
    } finally {
      journalOpenFailure.path = '';
      journalOpenFailure.count = 0;
      client.close();
    }
  });
});

describe('ADR enumeration survives a docs/adr that is not a directory (20261204-171053:P2:6)', () => {
  it('answers 200 on the document routes and /api/findings when a regular file occupies docs/adr', async () => {
    const { cwd } = fabricate();
    rmSync(join(cwd, 'docs', 'adr'), { recursive: true, force: true });
    put(cwd, 'docs/adr', 'not a directory\n');
    const p = await panel(cwd);

    const docs = await p.get('/api/docs');
    expect(docs.status).toBe(200);
    expect(docs.body.docs.map((d: { path: string }) => d.path)).toContain('docs/SPEC.md');
    expect(docs.body.docs.some((d: { kind: string; root: string }) => d.kind === 'adr' && d.root === 'repo')).toBe(false);
    expect((await p.get('/api/docs/file?root=repo&path=docs%2FSPEC.md')).status).toBe(200);
    expect((await p.get('/api/findings')).status).toBe(200);
  });
});

describe('journal run filter checks every named run against the run directories (20261204-171053:P2:7)', () => {
  it('rejects an explicit empty runId on journal history and stream', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);
    const token = encodeURIComponent(p.server.token);
    const history = await p.get('/api/journal?runId=');
    const client = await stream(p.port, `/api/journal/stream?token=${token}&runId=`);
    client.close();

    expect([history.status, client.res.statusCode]).toEqual([404, 404]);
  });

  it('404s an explicit runId whose run directory is gone, even when it is the current run, and still defaults to it', async () => {
    const { cwd } = fabricate();
    rmSync(join(cwd, '.kalfa', 'runs', RUN_ID), { recursive: true, force: true });
    const p = await panel(cwd);
    const token = encodeURIComponent(p.server.token);

    expect((await p.get(`/api/journal?runId=${RUN_ID}`)).status).toBe(404);
    expect((await p.get(`/api/journal/stream?token=${token}&runId=${RUN_ID}`)).status).toBe(404);

    const current = (await p.get('/api/journal')).body;
    expect(current.runId).toBe(RUN_ID);
    expect(current.events.map((e: { seq: number }) => e.seq)).toEqual([3, 4]);
  });
});
