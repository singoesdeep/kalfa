import { afterEach, describe, expect, it, vi } from 'vitest';
import { appendFileSync, existsSync, mkdirSync, readFileSync, renameSync, symlinkSync, utimesSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { AUTONOMY_CONTRACT } from '../src/prompts/contract.js';
import { cleanup, fabricate, gitRepo, panel, put, temp, PARENT_ID, RUN_ID, CONFIG } from './panel-repo.js';

afterEach(cleanup);
afterEach(() => vi.unstubAllEnvs());

const ROUTES = [
  '/api/overview',
  '/api/auto',
  '/api/queue',
  '/api/plan',
  '/api/config',
  '/api/doctor',
  '/api/contract',
  '/api/runs',
  '/api/journal',
  '/api/findings',
  '/api/docs',
];

describe('read API in a repository with nothing in it', () => {
  it('GET /api/doctor checks cleanliness without refreshing the Git index', async () => {
    vi.stubEnv('GIT_OPTIONAL_LOCKS', '1');
    const cwd = gitRepo({ commit: true });
    const indexPath = join(cwd, '.git', 'index');
    const originalIndex = readFileSync(indexPath);
    // Keep the content clean while making the index's cached stat data stale.
    const older = new Date('2000-01-01T00:00:00Z');
    utimesSync(join(cwd, 'README.md'), older, older);
    const p = await panel(cwd);

    const report = await p.get('/api/doctor');

    expect(report.status).toBe(200);
    expect(report.body.checks).toContainEqual(expect.objectContaining({ id: 'git-clean', status: 'ok' }));
    expect(readFileSync(indexPath).equals(originalIndex)).toBe(true);
  });

  it('answers 200 with null or empty values on every route, and creates no .kalfa/', async () => {
    const cwd = gitRepo();
    const p = await panel(cwd);
    for (const route of ROUTES) {
      const res = await p.get(route);
      expect(res.status, route).toBe(200);
    }

    const overview = (await p.get('/api/overview')).body;
    expect(overview.run).toBeNull();
    expect(overview.live).toBe(false);
    expect(overview.lock).toBeNull();
    expect(overview.plan).toBeNull();
    expect(overview.costUsd).toBeNull();
    expect(overview.chain).toBeNull();
    expect(overview.autopilot).toBeNull();
    expect((await p.get('/api/auto')).body).toBeNull();
    expect((await p.get('/api/queue')).body).toEqual({ queue: null, file: null });
    expect(overview.repo.head).toBeNull();

    const plan = (await p.get('/api/plan')).body;
    expect(plan.plan).toBeNull();
    expect(plan.order).toBeNull();

    const config = (await p.get('/api/config')).body;
    expect(config.config).toBeNull();
    expect(config.raw).toBeNull();

    expect((await p.get('/api/runs')).body).toEqual({ runs: [] });
    expect((await p.get('/api/journal')).body).toEqual({ runId: null, events: [], problem: null });
    expect((await p.get('/api/findings')).body).toEqual({ ledger: null, trend: [], reviews: [] });
    expect((await p.get('/api/docs')).body).toEqual({ docs: [] });

    // An unknown run is a 404, never a 5xx, even with no runs directory.
    expect((await p.get(`/api/runs/${RUN_ID}`)).status).toBe(404);
    expect((await p.get(`/api/runs/${RUN_ID}/artifact?path=x`)).status).toBe(404);
    expect((await p.get('/api/docs/file?root=repo&path=docs%2FSPEC.md')).status).toBe(404);

    // Reading is all it did.
    expect(existsSync(join(cwd, '.kalfa'))).toBe(false);
  });

  it('answers in a directory that is not a git repository too', async () => {
    const cwd = temp('kalfa-panel-nogit-');
    const p = await panel(cwd);
    for (const route of ROUTES) expect((await p.get(route)).status, route).toBe(200);
    const overview = (await p.get('/api/overview')).body;
    expect(overview.repo.branch).toBeNull();
    expect(overview.repo.head).toBeNull();
  });
});

describe('autopilot read API', () => {
  const checkpoint = (cwd: string, chainId: string, startedAt: string, ...followups: string[]) => {
    const state = {
      chainId, startedAt, phase: 'ended', endReason: 'converged',
      runs: [chainId, ...followups].map((runId) => ({ runId })),
    };
    put(cwd, `.kalfa/auto/${chainId}.json`, JSON.stringify(state));
    return state;
  };

  it('serves the latest checkpoint and looks up the displayed run in an older chain', async () => {
    const { cwd, journal } = fabricate();
    const newer = '20261202-100000';
    const older = checkpoint(cwd, PARENT_ID, '2026-11-30T09:00:00Z', RUN_ID);
    const latest = checkpoint(cwd, newer, '2026-12-02T10:00:00Z');
    const events = [
      { type: 'auto_round', chainId: older.chainId, runId: RUN_ID, round: 1 },
      { type: 'auto_end', chainId: older.chainId, runId: PARENT_ID, reason: 'converged' },
      { type: 'auto_start', chainId: newer, runId: newer },
    ];
    appendFileSync(journal, events.map((e) => JSON.stringify({ at: '2026-12-02T10:00:00Z', ...e })).join('\n') + '\n');
    const p = await panel(cwd);
    expect((await p.get('/api/auto')).body).toEqual(latest);
    expect((await p.get('/api/overview')).body.autopilot).toMatchObject({
      chainId: PARENT_ID, round: 1, hasReport: false, latestEvent: { event: events[1] },
    });
    const route = `/api/auto/${PARENT_ID}/report`;
    expect((await p.get(route)).status).toBe(404);
    put(cwd, `.kalfa/auto/${PARENT_ID}/REPORT.md`, '# Converged\n');
    const report = await p.get(route);
    expect(report.status).toBe(200);
    expect(report.body).toEqual({ text: '# Converged\n', size: 12, truncated: false });
    expect((await p.get('/api/overview')).body.autopilot.hasReport).toBe(true);
  });

  it('keeps the round-zero plan snapshot of a chain out of GET /api/auto', async () => {
    const { cwd } = fabricate();
    const state = checkpoint(cwd, PARENT_ID, '2026-11-30T09:00:00Z', RUN_ID);
    const secret = 'Rotate the external vault credentials';
    const withPlan = {
      ...state,
      planPath: '/outside/the/repository/custom-plan.json',
      plan: { version: 1, goal: 'External goal', tasks: [{ id: 'S1', title: secret, acceptance: ['no external acceptance text'] }] },
    };
    const file = `.kalfa/auto/${PARENT_ID}.json`;
    put(cwd, file, JSON.stringify(withPlan));
    const p = await panel(cwd);
    const res = await p.get('/api/auto');
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ ...state, planPath: withPlan.planPath });
    expect(res.body).not.toHaveProperty('plan');
    expect(res.text).not.toContain(secret);
    expect(res.text).not.toContain('no external acceptance text');
    expect(JSON.parse(readFileSync(join(cwd, file), 'utf8')).plan.tasks[0].title).toBe(secret);
  });

  it('reads only what was appended to the journal on each overview poll, and starts over when it is truncated', async () => {
    const { cwd, journal } = fabricate();
    checkpoint(cwd, PARENT_ID, '2026-11-30T09:00:00Z', RUN_ID);
    const line = (e: Record<string, unknown>) => JSON.stringify({ at: '2026-12-02T10:00:00Z', ...e }) + '\n';
    const history = Array.from({ length: 2000 }, (_, i) => line({ type: 'note', runId: RUN_ID, n: i })).join('');
    const first = { type: 'auto_round', chainId: PARENT_ID, runId: RUN_ID, round: 1 };
    appendFileSync(journal, history + line(first));
    const p = await panel(cwd);
    // Four fabricated events, the history, then the auto event.
    expect((await p.get('/api/overview')).body.autopilot.latestEvent).toMatchObject({ seq: 2005, event: first });

    const next = { type: 'auto_end', chainId: PARENT_ID, runId: RUN_ID, reason: 'converged' };
    appendFileSync(journal, line(next));
    const parse = vi.spyOn(JSON, 'parse');
    try {
      const body = (await p.get('/api/overview')).body;
      expect(body.autopilot.latestEvent).toMatchObject({ seq: 2006, event: next });
      // State, lock, checkpoint and response parsing: a handful, never the 2006 journal lines again.
      expect(parse.mock.calls.length).toBeLessThan(100);
    } finally {
      parse.mockRestore();
    }

    // Truncated and rewritten: the index starts over with the new contents.
    const rewritten = { type: 'auto_start', chainId: PARENT_ID, runId: PARENT_ID };
    writeFileSync(journal, line(rewritten));
    expect((await p.get('/api/overview')).body.autopilot.latestEvent).toMatchObject({ seq: 1, event: rewritten });

    // Replaced by a longer file renamed over it: no shrink to see, a different file.
    const replacement = { type: 'auto_round', chainId: PARENT_ID, runId: RUN_ID, round: 3 };
    const sibling = `${journal}.new`;
    writeFileSync(sibling, line({ type: 'note', runId: RUN_ID }).repeat(3) + line(replacement));
    renameSync(sibling, journal);
    expect((await p.get('/api/overview')).body.autopilot.latestEvent).toMatchObject({ seq: 4, event: replacement });
  });

  it('notices a journal rewritten in place to the same size between overview polls (20261206-001551:C2.5:1)', async () => {
    const { cwd, journal } = fabricate();
    checkpoint(cwd, PARENT_ID, '2026-11-30T09:00:00Z', RUN_ID);
    const line = (e: Record<string, unknown>) => JSON.stringify({ at: '2026-12-02T10:00:00Z', ...e }) + '\n';
    const before = readFileSync(journal, 'utf8');
    const first = { type: 'auto_round', chainId: PARENT_ID, runId: RUN_ID, round: 1 };
    appendFileSync(journal, line(first));
    const p = await panel(cwd);
    expect((await p.get('/api/overview')).body.autopilot.latestEvent).toMatchObject({ seq: 5, event: first });

    // The same file, the same byte length, the autopilot event gone.
    const size = readFileSync(journal).length;
    const gone = { type: 'note', runId: RUN_ID, pad: '' };
    gone.pad = 'x'.repeat(size - Buffer.byteLength(before + line(gone)));
    const rewritten = before + line(gone);
    expect(Buffer.byteLength(rewritten)).toBe(size);
    writeFileSync(journal, rewritten);
    expect((await p.get('/api/overview')).body.autopilot.latestEvent).toBeNull();

    // Rewritten longer in place: the seq overview gives is the one GET /api/journal gives.
    const replacement = { type: 'auto_end', chainId: PARENT_ID, runId: RUN_ID, reason: 'converged' };
    const longer = line({ type: 'note', runId: RUN_ID }).repeat(12) + line(replacement);
    expect(Buffer.byteLength(longer)).toBeGreaterThan(size);
    writeFileSync(journal, longer);
    const served = (await p.get('/api/overview')).body.autopilot.latestEvent;
    expect(served).toMatchObject({ seq: 13, event: replacement });
    const journalSeq = (await p.get('/api/journal')).body.events.find((e: { event: { type: string } }) => e.event.type === 'auto_end').seq;
    expect(served.seq).toBe(journalSeq);
  });

  it('keeps a multibyte character an overview poll split in two (20261206-001551:C2.5:2)', async () => {
    const { cwd, journal } = fabricate();
    checkpoint(cwd, PARENT_ID, '2026-11-30T09:00:00Z', RUN_ID);
    const p = await panel(cwd);
    expect((await p.get('/api/overview')).body.autopilot.latestEvent).toBeNull();

    const round = { at: '2026-12-02T10:00:00Z', type: 'auto_round', chainId: PARENT_ID, runId: RUN_ID, round: 1, branch: 'kalfa/ünïcødé-λ' };
    const bytes = Buffer.from(JSON.stringify(round) + '\n', 'utf8');
    // Cut inside the two bytes of "ü".
    const cut = bytes.indexOf(Buffer.from('ü', 'utf8')) + 1;
    appendFileSync(journal, bytes.subarray(0, cut));
    expect((await p.get('/api/overview')).body.autopilot.latestEvent).toBeNull();
    appendFileSync(journal, bytes.subarray(cut));
    const served = (await p.get('/api/overview')).body.autopilot.latestEvent;
    expect(served).toMatchObject({ seq: 5, event: round });
    expect(served.event.branch).toBe('kalfa/ünïcødé-λ');
  });

  it('refuses traversal, a report without a checkpoint and a mismatched checkpoint', async () => {
    const cwd = temp('kalfa-panel-auto-');
    put(cwd, `.kalfa/auto/${RUN_ID}/REPORT.md`, 'orphan report');
    put(cwd, `.kalfa/auto/${PARENT_ID}/REPORT.md`, 'mismatched report');
    put(cwd, `.kalfa/auto/${PARENT_ID}.json`, JSON.stringify({ chainId: RUN_ID }));
    const p = await panel(cwd);
    expect((await p.get('/api/auto')).body.problem).toMatch(/invalid autopilot chain/);
    for (const id of [RUN_ID, PARENT_ID, '..%2F..', 'a%5Cb', 'not-a-chain']) {
      expect((await p.get(`/api/auto/${id}/report`)).status, id).toBe(404);
    }
  });

  it('refuses a report directory redirected through a symlink or junction', async () => {
    const cwd = temp('kalfa-panel-auto-');
    const other = temp('kalfa-panel-other-');
    checkpoint(cwd, RUN_ID, '2026-12-01T12:28:08Z');
    put(other, 'REPORT.md', 'outside the repository');
    symlinkSync(other, join(cwd, '.kalfa', 'auto', RUN_ID), 'junction');
    const p = await panel(cwd);
    const report = await p.get(`/api/auto/${RUN_ID}/report`);
    expect(report.status).toBe(404);
    expect(report.text).not.toContain('outside the repository');
    expect((await p.get('/api/auto')).body.chainId).toBe(RUN_ID);
  });
});

describe('queue read API', () => {
  const QUEUE_ID = '20261207-110000';
  const CHAIN = '20261207-110500';
  const goals = [
    { id: 'G1', goal: 'Add a dark theme', status: 'done', chainId: CHAIN, finalBranch: 'kalfa/20261207-111500', endReason: 'converged', costUsd: 1.5, startedAt: '2026-12-07T11:05:00Z' },
    { id: 'G2', goal: 'Fix the login bug', status: 'failed', reason: 'the plan did not validate', costUsd: 0.25, startedAt: '2026-12-07T12:00:00Z' },
    { id: 'G3', goal: 'Write the docs', status: 'pending' },
  ];
  const state = (queueId: string, extra: Record<string, unknown> = {}) => ({
    version: 1, queueId, startedAt: '2026-12-07T11:00:00Z', baseSha: 'a'.repeat(40), baseBranch: 'main',
    goals, costUsd: 1.75, ...extra,
  });

  it('serves the newest queue state as a view, with which goal reports the panel can show, and the queue file', async () => {
    const cwd = temp('kalfa-panel-queue-');
    put(cwd, '.kalfa/queue/20261201-090000.json', JSON.stringify(state('20261201-090000', { goals: [] })));
    put(cwd, `.kalfa/queue/${QUEUE_ID}.json`, JSON.stringify(state(QUEUE_ID, {
      endReason: 'no_pending', finalBranch: 'kalfa/20261207-111500', finishedAt: '2026-12-07T13:00:00Z',
      current: { goalId: 'G3', phase: 'planning', planWorktree: { path: 'C:/elsewhere', token: 'secret-token' } },
    })));
    put(cwd, `.kalfa/auto/${CHAIN}.json`, JSON.stringify({ chainId: CHAIN, startedAt: '2026-12-07T11:05:00Z', phase: 'ended', endReason: 'converged', runs: [{ runId: CHAIN }] }));
    put(cwd, `.kalfa/auto/${CHAIN}/REPORT.md`, '# Converged\n');
    put(cwd, 'kalfa.queue.json', JSON.stringify({ version: 1, goals: [{ id: 'G1', goal: 'Add a dark theme', status: 'pending' }] }));
    const p = await panel(cwd);
    const body = (await p.get('/api/queue')).body;
    expect(body.queue).toEqual({
      queueId: QUEUE_ID,
      endReason: 'no_pending',
      costUsd: 1.75,
      finalBranch: 'kalfa/20261207-111500',
      current: { goalId: 'G3', phase: 'planning' },
      goals: [
        { id: 'G1', goal: 'Add a dark theme', status: 'done', chainId: CHAIN, finalBranch: 'kalfa/20261207-111500', endReason: 'converged', costUsd: 1.5, reportAvailable: true },
        { id: 'G2', goal: 'Fix the login bug', status: 'failed', reason: 'the plan did not validate', costUsd: 0.25, reportAvailable: false },
        { id: 'G3', goal: 'Write the docs', status: 'pending', reportAvailable: false },
      ],
    });
    expect(JSON.stringify(body)).not.toContain('secret-token');
    expect(body.file).toEqual({ version: 1, goals: [{ id: 'G1', goal: 'Add a dark theme', status: 'pending' }] });
    // The report the view links to is the one the existing route serves.
    expect((await p.get(`/api/auto/${CHAIN}/report`)).body.text).toBe('# Converged\n');
  });

  it('reports a malformed newest queue state and a malformed queue file as problems', async () => {
    const cwd = temp('kalfa-panel-queue-');
    put(cwd, '.kalfa/queue/20261201-090000.json', JSON.stringify(state('20261201-090000')));
    put(cwd, `.kalfa/queue/${QUEUE_ID}.json`, '{"version": 1, "queueId": ');
    put(cwd, 'kalfa.queue.json', JSON.stringify({ version: 1, goals: [{ id: 'nope', goal: '', status: 'pending' }] }));
    const p = await panel(cwd);
    const res = await p.get('/api/queue');
    expect(res.status).toBe(200);
    expect(res.body.queue.problem).toMatch(new RegExp(`^invalid queue state at \.kalfa/queue/${QUEUE_ID}\.json: `));
    expect(res.body.file.problem).toMatch(/not a valid queue file/);

    put(cwd, `.kalfa/queue/${QUEUE_ID}.json`, JSON.stringify(state('20261207-120000')));
    expect((await p.get('/api/queue')).body.queue.problem).toBe(`invalid queue state at .kalfa/queue/${QUEUE_ID}.json`);
  });

  it("never reads a queue state or a chain report through a path with '..' or a redirected queue directory", async () => {
    const cwd = temp('kalfa-panel-queue-');
    const other = temp('kalfa-panel-other-');
    // A goal whose chain id climbs out of .kalfa/auto: no report, though the climbed-to files exist.
    const climbing = '../../outside';
    put(cwd, 'outside.json', JSON.stringify({ chainId: climbing, runs: [] }));
    put(cwd, 'outside/REPORT.md', 'outside the state directory');
    put(cwd, `.kalfa/queue/${QUEUE_ID}.json`, JSON.stringify(state(QUEUE_ID, { goals: [{ id: 'G1', goal: 'g', status: 'done', chainId: climbing }] })));
    // A state file named with '..' is not a queue state name, newer or not.
    put(cwd, '.kalfa/queue/..99999999-999999.json', JSON.stringify(state('99999999-999999')));
    const p = await panel(cwd);
    const body = (await p.get('/api/queue')).body;
    expect(body.queue.queueId).toBe(QUEUE_ID);
    expect(body.queue.goals[0]).toMatchObject({ chainId: climbing, reportAvailable: false });

    // The queue directory redirected out of the repository is never read.
    const redirected = temp('kalfa-panel-queue-');
    put(other, `${QUEUE_ID}.json`, JSON.stringify(state(QUEUE_ID)));
    mkdirSync(join(redirected, '.kalfa'), { recursive: true });
    symlinkSync(other, join(redirected, '.kalfa', 'queue'), 'junction');
    const q = await panel(redirected);
    expect((await q.get('/api/queue')).body).toEqual({ queue: null, file: null });
  });
});

describe('read API over a fabricated run', () => {
  it('GET /api/overview: run, liveness, lock, plan joined to states, counts, cost, chain, worktree, git', async () => {
    const { cwd, worktree } = fabricate();
    const p = await panel(cwd);
    const res = await p.get('/api/overview');
    expect(res.status).toBe(200);
    const o = res.body;
    expect(o.run.runId).toBe(RUN_ID);
    expect(o.live).toBe(false);
    // Only pid and start time from the lock.
    expect(o.lock).toEqual({ pid: 999999, startedAt: '2026-12-01T12:28:08.421Z' });
    expect(res.text).not.toContain('secret-flag');

    expect(o.plan.goal).toBe('Ship the thing');
    expect(o.plan.tasks.map((t: { id: string }) => t.id)).toEqual(['R1', 'R2', 'R5']);
    const r2 = o.plan.tasks.find((t: { id: string }) => t.id === 'R2');
    expect(r2.record.status).toBe('done');
    expect(r2.deps).toEqual(['R1']);
    expect(o.counts).toEqual({ pending: 0, running: 2, done: 1, blocked: 0, skipped: 0 });

    expect(typeof o.costUsd).toBe('number');
    expect(o.costEstimated).toBe(true);
    expect(o.chain.parentRunId).toBe(PARENT_ID);
    expect(o.chain.costUsd).toBeCloseTo(o.costUsd + 1.5, 6);
    expect(o.chain.runs).toBe(2);
    expect(o.worktree).toBe(worktree);
    expect(o.branch).toBe(`kalfa/${RUN_ID}`);
    expect(typeof o.repo.name).toBe('string');
    expect(o.repo.branch).toMatch(/\S/);
    expect(o.repo.head).toMatch(/^[0-9a-f]{40}$/);
  });

  it('GET /api/overview reports live when the lock names the run and its pid is alive', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd, { isAlive: (pid) => pid === 999999 });
    expect((await p.get('/api/overview')).body.live).toBe(true);
  });

  it('GET /api/plan: plan, order, blast radius, dependency warnings, waves', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);
    const res = await p.get('/api/plan');
    expect(res.status).toBe(200);
    const b = res.body;
    expect(b.plan.goal).toBe('Ship the thing');
    expect(b.order).toEqual(['R1', 'R2', 'R5']);
    expect(b.blastRadius).toEqual({ R1: 2, R2: 0, R5: 0 });
    expect(b.deps.isChain).toBe(false);
    expect(b.deps.worst).toEqual({ taskId: 'R1', count: 2 });
    expect(b.deps.unshared).toEqual([{ taskId: 'R2', dep: 'R1', files: ['b.ts'], depFiles: ['a.ts'] }]);
    expect(Array.isArray(b.warnings)).toBe(true);
    expect(b.warnings.join('\n')).toContain('R2');
    expect(b.waves.parallel).toBe(2);
    expect(b.waves.waves).toEqual([['R1'], ['R2', 'R5']]);
    expect(b.waves.lines[0]).toContain('policy.parallel: 2');
  });

  it('GET /api/config: parsed config, its path and the raw text', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);
    const b = (await p.get('/api/config')).body;
    expect(b.path).toBe(join(cwd, 'kalfa.yaml'));
    expect(b.raw).toBe(CONFIG);
    expect(b.config.agents.builder.provider).toBe('claude');
    expect(b.config.policy.parallel).toBe(2);
  });

  it('GET /api/doctor: the DoctorReport, with the injected probe', async () => {
    const { cwd } = fabricate();
    const probed: string[] = [];
    const p = await panel(cwd, {
      probe: async (binary) => {
        probed.push(binary);
        return { found: true, version: '9.9.9' };
      },
    });
    const b = (await p.get('/api/doctor')).body;
    expect(typeof b.ok).toBe('boolean');
    expect(Array.isArray(b.checks)).toBe(true);
    expect(b.checks.map((c: { id: string }) => c.id)).toContain('config');
    expect(Object.keys(b.counts).sort()).toEqual(['fail', 'ok', 'skip', 'warn']);
    expect(probed.sort()).toEqual(['claude', 'codex']);
  });

  it('GET /api/contract: the autonomy contract', async () => {
    const p = await panel(gitRepo());
    expect((await p.get('/api/contract')).body).toEqual({ text: AUTONOMY_CONTRACT });
  });

  it('GET /api/runs: every run directory newest first, each from its own state file', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);
    const { runs } = (await p.get('/api/runs')).body;
    expect(runs.map((r: { runId: string }) => r.runId)).toEqual([RUN_ID, PARENT_ID]);

    const [current, parent] = runs;
    expect(current.current).toBe(true);
    expect(current.goal).toBe('Ship the thing');
    expect(current.state.counts.done).toBe(1);
    expect(current.state.costEstimated).toBe(true);
    expect(current.state.startedAt).toBe('2026-12-01T12:28:08.631Z');
    expect(current.state.finishedAt).toBeNull();
    expect(current.state.branch).toBe(`kalfa/${RUN_ID}`);
    expect(current.state.parentRunId).toBe(PARENT_ID);

    expect(parent.current).toBe(false);
    expect(parent.goal).toBe('The parent goal');
    expect(parent.state.costUsd).toBe(1.5);
    expect(parent.state.finishedAt).toBe('2026-11-30T10:00:00.000Z');
    expect(parent.state.branch).toBe('kalfa/parent');
    expect(parent.state.parentRunId).toBeNull();
  });

  it('GET /api/runs lists a run directory with no state as null, and an unreadable one as a problem', async () => {
    const { cwd } = fabricate();
    mkdirSync(join(cwd, '.kalfa', 'runs', '20261101-000000'), { recursive: true });
    put(cwd, '.kalfa/runs/20261102-000000/state.json', '{ not json');
    const p = await panel(cwd);
    const res = await p.get('/api/runs');
    expect(res.status).toBe(200);
    const byId = Object.fromEntries(res.body.runs.map((r: { runId: string }) => [r.runId, r]));
    expect(byId['20261101-000000'].state).toBeNull();
    expect(byId['20261102-000000'].state.problem).toMatch(/not valid JSON/);
  });

  it('GET /api/runs/:runId: tasks, and per task its attempts with artifact files', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);
    const res = await p.get(`/api/runs/${RUN_ID}`);
    expect(res.status).toBe(200);
    const b = res.body;
    expect(b.runId).toBe(RUN_ID);
    expect(b.goal).toBe('Ship the thing');
    expect(b.state.runId).toBe(RUN_ID);
    expect(b.tasks.map((t: { id: string }) => t.id)).toEqual(['R1', 'R2', 'R5']);

    const r2 = b.tasks.find((t: { id: string }) => t.id === 'R2');
    expect(r2.record.status).toBe('done');
    expect(r2.attempts).toHaveLength(1);
    expect(r2.attempts[0].attempt).toBe(1);
    expect(r2.attempts[0].record.outcome).toBeDefined();
    const files = Object.fromEntries(
      r2.attempts[0].files.map((f: { path: string; kind: string; size: number }) => [f.path, f]),
    );
    const base = 'artifacts/R2/1';
    expect(files[`${base}/diff.patch`]).toEqual({ path: `${base}/diff.patch`, size: 32, kind: 'diff' });
    expect(files[`${base}/builder.report.md`].kind).toBe('markdown');
    expect(files[`${base}/review.findings.json`].kind).toBe('findings');
    expect(files[`${base}/decision.json`].kind).toBe('decision');
    expect(files[`${base}/builder.tools.jsonl`].kind).toBe('jsonl');
    expect(files[`${base}/gates/typecheck.stdout.log`].kind).toBe('gate');

    // An attempt the state never recorded still shows its files.
    const r1 = b.tasks.find((t: { id: string }) => t.id === 'R1');
    expect(r1.attempts).toEqual([
      { attempt: 1, record: null, files: [{ path: 'artifacts/R1/1/builder.stdout.log', size: 8, kind: 'text' }] },
    ]);
    // Run-level files, outside any attempt.
    expect(b.files.map((f: { path: string }) => f.path)).toContain('setup/setup.log');
  });

  it('GET /api/runs/:runId is 404 for anything that is not a run directory name', async () => {
    const { cwd } = fabricate();
    put(cwd, '.kalfa/not-a-run.txt', 'x');
    const p = await panel(cwd);
    for (const id of ['nope', '..', '%2e%2e', '.', '..%2F..', `${RUN_ID}%2F..`, '..%5C..', '%2Fetc', 'C%3A%5C', 'state.json']) {
      const res = await p.get(`/api/runs/${id}`);
      expect(res.status, id).toBe(404);
      expect(res.body.error.code).toBe('not_found');
    }
    expect((await p.get(`/api/runs/${PARENT_ID}`)).status).toBe(200);
  });

  it('GET /api/runs/:runId/artifact: one file as text', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);
    const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=${encodeURIComponent('artifacts/R2/1/diff.patch')}`);
    expect(res.status).toBe(200);
    expect(res.body).toEqual({
      path: 'artifacts/R2/1/diff.patch',
      text: 'diff --git a/b.ts b/b.ts\n+added\n',
      size: 32,
      truncated: false,
    });
  });

  it('GET /api/runs/:runId/artifact truncates past 2 MB and says how big the file is', async () => {
    const { cwd } = fabricate();
    const size = 2 * 1024 * 1024 + 4096;
    put(cwd, `.kalfa/runs/${RUN_ID}/artifacts/R2/1/builder.stdout.log`, Buffer.alloc(size, 'a'));
    const p = await panel(cwd);
    const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=artifacts%2FR2%2F1%2Fbuilder.stdout.log`);
    expect(res.status).toBe(200);
    expect(res.body.truncated).toBe(true);
    expect(res.body.size).toBe(size);
    expect(res.body.text.length).toBe(2 * 1024 * 1024);
  });

  it('GET /api/runs/:runId/artifact is 404 for a path that escapes the run directory', async () => {
    const { cwd } = fabricate();
    const outside = put(cwd, 'outside.txt', 'not an artifact');
    const p = await panel(cwd);
    const bad = [
      '../../state.json',
      'artifacts/../../../kalfa.yaml',
      '..%2F..%2F..%2F.env',
      encodeURIComponent(outside),
      encodeURIComponent(join(cwd, '.env')),
      '%2Fetc%2Fpasswd',
      'artifacts%5C..%5C..%5C..%5C.env',
      'C%3A%5CWindows%5Cwin.ini',
      'artifacts/R2/1',
      '',
      'artifacts/R2/1/missing.txt',
    ];
    for (const path of bad) {
      const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=${path}`);
      expect(res.status, path).toBe(404);
    }
    expect((await p.get(`/api/runs/${RUN_ID}/artifact`)).status).toBe(404);
  });

  it('GET /api/runs/:runId/artifact is 404 for a symlink that points out of the run directory', async (ctx) => {
    const { cwd } = fabricate();
    const link = join(cwd, '.kalfa', 'runs', RUN_ID, 'artifacts', 'R2', '1', 'escape.log');
    try {
      symlinkSync(join(cwd, '.env'), link, 'file');
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      if (process.platform === 'win32' && (code === 'EPERM' || code === 'EACCES')) return ctx.skip();
      throw err;
    }
    const p = await panel(cwd);
    const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=artifacts%2FR2%2F1%2Fescape.log`);
    expect(res.status).toBe(404);
    expect(res.text).not.toContain('SECRET');
  });

  it('GET /api/runs/:runId/artifact serves only artifact files, never .env, state.json or stray run files', async () => {
    const { cwd } = fabricate();
    const run = `.kalfa/runs/${RUN_ID}`;
    put(cwd, `${run}/.env`, 'SECRET=run-root\n');
    put(cwd, `${run}/artifacts/R2/1/.env`, 'SECRET=attempt\n');
    put(cwd, `${run}/artifacts/R2/1/gates/.env.local`, 'SECRET=gate\n');
    put(cwd, `${run}/artifacts/R2/.env`, 'SECRET=task\n');
    put(cwd, `${run}/artifacts/R2/notes.txt`, 'SECRET=not-in-an-attempt\n');
    put(cwd, `${run}/state.json`, '{"SECRET":"state"}\n');
    put(cwd, `${run}/notes.txt`, 'SECRET=stray\n');
    put(cwd, `${run}/plan.rev-1.md`, '# why the plan changed\n');
    const p = await panel(cwd);

    for (const rel of [
      '.env',
      'artifacts/R2/1/.env',
      'artifacts/R2/1/gates/.env.local',
      'artifacts/R2/.env',
      'artifacts/R2/notes.txt',
      'state.json',
      'notes.txt',
    ]) {
      const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=${encodeURIComponent(rel)}`);
      expect(res.status, rel).toBe(404);
      expect(res.text, rel).not.toContain('SECRET');
    }
    const rev = await p.get(`/api/runs/${RUN_ID}/artifact?path=plan.rev-1.md`);
    expect(rev.status).toBe(200);
    expect(rev.body.text).toBe('# why the plan changed\n');
    const setup = await p.get(`/api/runs/${RUN_ID}/artifact?path=setup%2Fsetup.log`);
    expect(setup.status).toBe(200);

    // The listing offers exactly what the route serves.
    const detail = (await p.get(`/api/runs/${RUN_ID}`)).body;
    const listed = [
      ...detail.files.map((f: { path: string }) => f.path),
      ...detail.tasks.flatMap((t: { attempts: Array<{ files: Array<{ path: string }> }> }) =>
        t.attempts.flatMap((a) => a.files.map((f) => f.path)),
      ),
    ];
    expect(detail.files.map((f: { path: string }) => f.path).sort()).toEqual(['plan.rev-1.md', 'setup/setup.log']);
    expect(listed.some((path: string) => /\.env|state\.json|notes\.txt/.test(path))).toBe(false);
    expect(JSON.stringify(detail)).not.toContain('SECRET');
  });

  it('GET /api/runs/:runId/artifact is 404 for a symlink inside the artifacts that points at a run file it does not serve', async (ctx) => {
    const { cwd } = fabricate();
    const run = join(cwd, '.kalfa', 'runs', RUN_ID);
    put(cwd, `.kalfa/runs/${RUN_ID}/.env`, 'SECRET=run-root\n');
    const link = join(run, 'artifacts', 'R2', '1', 'innocent.log');
    try {
      symlinkSync(join(run, '.env'), link, 'file');
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      if (process.platform === 'win32' && (code === 'EPERM' || code === 'EACCES')) return ctx.skip();
      throw err;
    }
    const p = await panel(cwd);
    const res = await p.get(`/api/runs/${RUN_ID}/artifact?path=artifacts%2FR2%2F1%2Finnocent.log`);
    expect(res.status).toBe(404);
    expect(res.text).not.toContain('SECRET');
  });

  it('survives journal entries that are JSON but not events: reported as a problem, later events still served', async () => {
    const { cwd, journal } = fabricate();
    appendFileSync(
      journal,
      [
        '[1, 2, 3]',
        '42',
        'null',
        '"a string"',
        JSON.stringify({ type: 'task_done', at: 'x', runId: 7 }),
        JSON.stringify({ type: 'task_done', runId: RUN_ID }),
        JSON.stringify({ type: 'task_done', at: 'x', runId: RUN_ID, taskId: { nested: true } }),
        // Well-formed at the top, odd inside: `describe` would throw on these.
        JSON.stringify({ at: '2026-12-01T12:30:00.000Z', runId: RUN_ID, type: 'gates_done', taskId: 'R1', results: 'oops' }),
        JSON.stringify({ at: '2026-12-01T12:30:01.000Z', runId: RUN_ID, type: 'task_landed', taskId: 'R1', over: 'R2' }),
        JSON.stringify({ at: '2026-12-01T12:31:00.000Z', runId: RUN_ID, type: 'task_done', taskId: 'R1', attempt: 1, commit: '0123456789ab' }),
      ].join('\n') + '\n',
    );
    const p = await panel(cwd);

    const res = await p.get('/api/journal');
    expect(res.status).toBe(200);
    expect(res.body.problem).toBe('7 journal entries are not a valid event and were skipped');
    expect(res.body.events.map((e: { seq: number }) => e.seq)).toEqual([3, 4, 5, 6, 7]);
    expect(res.body.events[2]).toMatchObject({ seq: 5, description: null });
    expect(res.body.events[3]).toMatchObject({ seq: 6, description: null });
    expect(res.body.events[4].description).toBe('R1/1 DONE 01234567');

    expect((await p.get('/api/runs')).status).toBe(200);
    const detail = await p.get(`/api/runs/${RUN_ID}`);
    expect(detail.status).toBe(200);
    expect(detail.body.goal).toBe('Ship the thing');
    expect((await p.get('/api/overview')).status).toBe(200);
  });

  it('GET /api/docs never lists or serves a document that is a symlink, even one pointing inside the repository', async (ctx) => {
    const { cwd } = fabricate();
    const link = join(cwd, 'docs', 'review', 'round-2.md');
    try {
      symlinkSync(join(cwd, '.env'), link, 'file');
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      if (process.platform === 'win32' && (code === 'EPERM' || code === 'EACCES')) return ctx.skip();
      throw err;
    }
    const p = await panel(cwd);
    const { docs } = (await p.get('/api/docs')).body;
    expect(docs.map((d: { path: string }) => d.path)).not.toContain('docs/review/round-2.md');
    const res = await p.get('/api/docs/file?root=repo&path=docs%2Freview%2Fround-2.md');
    expect(res.status).toBe(404);
    expect(res.text).not.toContain('SECRET');
  });

  it('GET /api/journal: events for a run with their one-line descriptions, after a sequence number', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);

    const current = (await p.get('/api/journal')).body;
    expect(current.runId).toBe(RUN_ID);
    expect(current.events.map((e: { seq: number }) => e.seq)).toEqual([3, 4]);
    expect(current.events[0].description).toBe('run started — 3 tasks on kalfa/x');
    expect(current.events[1].description).toBe('R2/1 DONE abcdef01');
    expect(current.events[1].event.type).toBe('task_done');

    const parent = (await p.get(`/api/journal?runId=${PARENT_ID}`)).body;
    expect(parent.events.map((e: { event: { type: string } }) => e.event.type)).toEqual(['run_start', 'run_end']);
    expect(parent.events[1].description).toBe('run finished');

    const after = (await p.get('/api/journal?after=3')).body;
    expect(after.events.map((e: { seq: number }) => e.seq)).toEqual([4]);

    expect((await p.get('/api/journal?after=-1')).status).toBe(400);
    expect((await p.get('/api/journal?runId=..')).status).toBe(404);
    expect((await p.get('/api/journal?runId=nope')).status).toBe(404);
  });

  it('GET /api/findings: the ledger, the round trend and the review documents', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);
    const b = (await p.get('/api/findings')).body;
    expect(b.ledger.findings).toHaveLength(1);
    expect(b.ledger.findings[0].id).toBe('f1');
    expect(b.trend).toEqual([{ round: 1, findings: 1, costUsd: 1.5 }]);
    expect(b.reviews.map((d: { path: string }) => d.path)).toEqual(['docs/review/round-1.md']);
  });

  it('GET /api/docs: ADRs, SPEC, review documents, and the worktree TASKS.md, BLOCKED.md and ADRs', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);
    const { docs } = (await p.get('/api/docs')).body;
    const keys = docs.map((d: { root: string; path: string }) => `${d.root}:${d.path}`);
    expect(keys).toEqual([
      'repo:docs/adr/0001-use-a-thing.md',
      'repo:docs/SPEC.md',
      'repo:docs/review/round-1.md',
      'worktree:TASKS.md',
      'worktree:BLOCKED.md',
      'worktree:docs/adr/0002-worktree-thing.md',
    ]);
    const adr = docs[0];
    expect(adr).toMatchObject({ kind: 'adr', number: 1, title: 'Use a thing', status: 'accepted' });
  });

  it('GET /api/docs/file serves a listed document and refuses everything else with 404', async () => {
    const { cwd } = fabricate();
    const p = await panel(cwd);

    const spec = await p.get('/api/docs/file?root=repo&path=docs%2FSPEC.md');
    expect(spec.status).toBe(200);
    expect(spec.body).toMatchObject({ root: 'repo', path: 'docs/SPEC.md', kind: 'spec', text: '# spec\n', truncated: false });

    const blocked = await p.get('/api/docs/file?root=worktree&path=BLOCKED.md');
    expect(blocked.status).toBe(200);
    expect(blocked.body.text).toBe('# blocked\n');

    for (const query of [
      'root=repo&path=.env',
      'root=repo&path=kalfa.yaml',
      'root=repo&path=docs%2Fadr%2FREADME.md',
      'root=repo&path=README.md',
      'root=repo&path=docs%2F..%2F.env',
      'root=repo&path=..%2F..%2Fetc%2Fpasswd',
      'root=repo&path=BLOCKED.md',
      'root=worktree&path=docs%2FSPEC.md',
      'root=elsewhere&path=docs%2FSPEC.md',
      `root=repo&path=${encodeURIComponent(join(cwd, 'docs', 'SPEC.md'))}`,
      'root=repo',
      '',
    ]) {
      const res = await p.get(`/api/docs/file?${query}`);
      expect(res.status, query).toBe(404);
    }
  });
});

describe('read API over files that do not parse', () => {
  it('reports a broken state file, plan, config and ledger as problems, not 500s', async () => {
    const cwd = gitRepo();
    put(cwd, '.kalfa/state.json', '{ "schemaVersion": 2, "runId": ');
    put(cwd, 'kalfa.plan.json', '{ "version": 1, "goal": "x", "tasks": [ { "id": "A" } ] }');
    put(cwd, 'kalfa.yaml', 'agents: [unclosed\n');
    put(cwd, 'kalfa.findings.json', '{ nope');
    const p = await panel(cwd);

    for (const route of ROUTES) expect((await p.get(route)).status, route).toBe(200);

    const overview = (await p.get('/api/overview')).body;
    expect(overview.run.problem).toMatch(/not valid JSON/);
    expect(overview.live).toBe(false);
    expect(overview.plan.problem).toMatch(/not valid/);

    const plan = (await p.get('/api/plan')).body;
    expect(plan.plan.problem).toMatch(/tasks/);
    expect(plan.order).toBeNull();

    const config = (await p.get('/api/config')).body;
    expect(config.config.problem).toMatch(/not valid YAML/);
    expect(config.raw).toBe('agents: [unclosed\n');

    const findings = (await p.get('/api/findings')).body;
    expect(findings.ledger.problem).toMatch(/not valid JSON/);
  });

  it('reports a plan that is not JSON at all as a problem', async () => {
    const cwd = gitRepo();
    put(cwd, 'kalfa.plan.json', 'not json');
    const p = await panel(cwd);
    const res = await p.get('/api/plan');
    expect(res.status).toBe(200);
    expect(res.body.plan.problem).toMatch(/could not be parsed/);
  });
});
