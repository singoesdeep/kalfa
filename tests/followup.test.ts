import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { buildProgram } from '../src/cli/program.js';
import { loadConfig, loadPlan } from '../src/config/load.js';
import { PolicySchema } from '../src/config/schema.js';
import {
  buildFollowupPlan,
  CHALLENGES_TITLE,
  maxFollowupRoundsFor,
  followup,
  readRunFindings,
  renumberMapFor,
  sourceArea,
} from '../src/followup/followup.js';
import {
  mergeIntoLedger,
  readLedger,
  reopenedEntry,
  roundFor,
  type Ledger,
  type LedgerEntry,
} from '../src/followup/ledger.js';
import { validateRevision, type ReplanInput } from '../src/plan/replan.js';
import { PlanSchema } from '../src/plan/schema.js';

/**
 * W4. Non-blocking findings landed silently and nothing carried them forward.
 *
 * Every test builds its own repository in a temp dir: a `.kalfa/` with a run
 * state, a journal and per-attempt `review.findings.json` artifacts.
 */

const RUN = '20261201-120000';
let dir: string;

const write = (rel: string, content: unknown): void => {
  const path = join(dir, rel);
  mkdirSync(join(path, '..'), { recursive: true });
  writeFileSync(path, typeof content === 'string' ? content : `${JSON.stringify(content, null, 2)}\n`, 'utf8');
};
const read = (rel: string): string => readFileSync(join(dir, rel), 'utf8');
const attempt = (task: string, n: number): string => `.kalfa/runs/${RUN}/artifacts/${task}/${n}`;

const RUN_PLAN = {
  version: 1,
  goal: 'Build the thing',
  tasks: [
    { id: 'T1', title: 'runner' },
    { id: 'T2', title: 'cli' },
    { id: 'T3', title: 'docs' },
  ],
};

function state(runId = RUN, extra: Record<string, unknown> = {}): Record<string, unknown> {
  const task = (id: string): Record<string, unknown> => ({ id, status: 'done', attempts: [], costUsd: 0, durationMs: 0 });
  return {
    schemaVersion: 2,
    runId,
    startedAt: '2026-12-01T12:00:00.000Z',
    finishedAt: '2026-12-01T13:00:00.000Z',
    planPath: 'kalfa.plan.json',
    tasks: { T1: task('T1'), T2: task('T2'), T3: task('T3') },
    replans: [],
    ...extra,
  };
}

function buildFixture(): void {
  write('.kalfa/.gitignore', '*\n');
  write('.kalfa/state.json', state());
  // The plan the run executed is still in place, as it is after a real run.
  write('kalfa.plan.json', RUN_PLAN);

  // T1: two reviewed attempts. Only the last one counts.
  write(`${attempt('T1', 1)}/review.findings.json`, {
    findings: [{ severity: 'blocker', summary: 'stale finding from attempt 1', file: 'src/runner/old.ts' }],
    discarded: [],
  });
  write(`${attempt('T1', 2)}/review.findings.json`, {
    findings: [
      {
        severity: 'major',
        summary: 'Lane landing contradicts ADR 0007 (see docs/adr/0007-cache.md)',
        file: 'src/runner/lanes.ts',
        line: 42,
        suggestion: 'Follow ADR-0007',
      },
      {
        severity: 'major',
        summary: 'claims a change the diff does not have',
        file: 'src/runner/ghost.ts',
        check: { status: 'unsupported', reason: 'not in the diff' },
      },
      { severity: 'minor', summary: 'retry count is off by one', file: 'src\\runner\\runner.ts', line: 7 },
    ],
    discarded: [{ severity: 'major', summary: 'claims a change the diff does not have', file: 'src/runner/ghost.ts' }],
  });
  // A later attempt that never reached review: not "reviewed", so skipped.
  write(`${attempt('T1', 3)}/builder.stdout.log`, 'killed\n');

  // T2: attempts 2 and 10 — numeric order, not string order.
  write(`${attempt('T2', 2)}/review.findings.json`, {
    findings: [{ severity: 'blocker', summary: 'old', file: 'src/cli/old.ts' }],
  });
  write(`${attempt('T2', 10)}/review.findings.json`, {
    findings: [
      {
        severity: 'major',
        summary: 'status reads the lock wrong; the fix belongs in src/runner/lanes.ts too',
        file: 'src/cli/main.ts',
        line: 300,
      },
    ],
  });

  // T3: a finding with no file.
  write(`${attempt('T3', 1)}/review.findings.json`, {
    findings: [{ severity: 'minor', summary: 'README never mentions followup', file: null, line: null }],
  });

  // The T1 records were renumbered when it landed: 0007 -> 0009.
  const events = [
    { at: 'x', runId: RUN, type: 'adrs_renumbered', taskId: 'T1', attempt: 2, renumbered: [{ from: '0007-cache.md', to: '0009-cache.md' }] },
    // Another run's renumbering of a task with the same id must not apply.
    { at: 'x', runId: 'other-run', type: 'adrs_renumbered', taskId: 'T1', attempt: 2, renumbered: [{ from: '0007-cache.md', to: '0042-cache.md' }] },
    // Nor another task's in this run.
    { at: 'x', runId: RUN, type: 'adrs_renumbered', taskId: 'T2', attempt: 10, renumbered: [{ from: '0003-x.md', to: '0005-x.md' }] },
  ];
  write('.kalfa/journal.jsonl', `${events.map((e) => JSON.stringify(e)).join('\n')}\nnot json\n`);
}

/** Runs `followup` with `--force` unless told otherwise: the fixture has a plan file in place. */
function run(opts: { runId?: string; force?: boolean; maxFollowupRounds?: number; maxFindingsPerTask?: number } = {}): { code: number; out: string } {
  let out = '';
  const code = followup({ cwd: dir, force: true, ...opts, write: (text) => void (out += text) });
  return { code, out };
}

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'kalfa-followup-'));
  buildFixture();
});

afterEach(() => {
  rmSync(dir, { recursive: true, force: true });
});

describe('kalfa followup: the ledger', () => {
  it('records the last reviewed attempt of each task, with stable ids and renumbered ADR references', () => {
    const { code } = run();
    expect(code).toBe(0);

    const ledger = JSON.parse(read('kalfa.findings.json')) as Ledger;
    expect(ledger.version).toBe(1);
    expect(ledger.findings.map((f) => f.id)).toEqual([
      `${RUN}:T1:1`,
      // T1:2 was refuted by git and is not carried forward; ids do not shift.
      `${RUN}:T1:3`,
      `${RUN}:T2:1`,
      `${RUN}:T3:1`,
    ]);

    const [lanes, runner, cli, docs] = ledger.findings;
    expect(lanes).toEqual({
      id: `${RUN}:T1:1`,
      runId: RUN,
      task: 'T1',
      attempt: 2,
      severity: 'major',
      file: 'src/runner/lanes.ts',
      line: 42,
      message: 'Lane landing contradicts ADR 0009 (see docs/adr/0009-cache.md)',
      suggestion: 'Follow ADR-0009',
      status: 'open',
      round: 1,
    });
    expect(runner!.file).toBe('src/runner/runner.ts');
    expect(cli!.message).toContain('status reads the lock wrong');
    expect(cli!.message).not.toContain('old');
    expect(docs!.file).toBeUndefined();
    expect(docs!.line).toBeUndefined();
    expect(JSON.stringify(ledger)).not.toContain('stale finding from attempt 1');
    expect(JSON.stringify(ledger)).not.toContain('0042');
  });

  it('is idempotent: a second run writes byte-identical files', () => {
    expect(run().code).toBe(0);
    const first = ['kalfa.findings.json', `docs/review/findings-${RUN}.md`, 'kalfa.plan.json'].map(read);
    const second = run();
    expect(second.code).toBe(0);
    expect(second.out).toContain('0 new');
    expect(['kalfa.findings.json', `docs/review/findings-${RUN}.md`, 'kalfa.plan.json'].map(read)).toEqual(first);
  });

  it('keeps what a builder recorded in the ledger, and drops handled findings from the list and plan', () => {
    run();
    const ledger = JSON.parse(read('kalfa.findings.json')) as Ledger;
    ledger.findings[0]!.status = 'fixed';
    ledger.findings[0]!.test = 'tests/lanes.test.ts > lands in order';
    (ledger.findings[0] as Record<string, unknown>)['note'] = 'added by hand';
    write('kalfa.findings.json', ledger);

    expect(run().code).toBe(0);
    const after = JSON.parse(read('kalfa.findings.json')) as Ledger;
    expect(after.findings).toHaveLength(4);
    expect(after.findings[0]).toMatchObject({
      status: 'fixed',
      test: 'tests/lanes.test.ts > lands in order',
      note: 'added by hand',
    });
    expect(read(`docs/review/findings-${RUN}.md`)).not.toContain(`${RUN}:T1:1`);
    expect(read('kalfa.plan.json')).not.toContain(`${RUN}:T1:1`);
  });

  it('refuses to start when the ledger is malformed, and writes nothing', () => {
    write('kalfa.findings.json', '{ nope');
    const before = read('kalfa.plan.json');
    const { code, out } = run();
    expect(code).toBe(1);
    expect(out).toContain('kalfa.findings.json is not valid JSON');
    expect(read('kalfa.plan.json')).toBe(before);
    expect(existsSync(join(dir, 'docs', 'review'))).toBe(false);
  });
});

describe('kalfa followup: an unreadable latest review', () => {
  const t1 = `.kalfa/runs/${RUN}/artifacts/T1/2/review.findings.json`;

  const expectNothingWritten = (planBefore: string): void => {
    expect(existsSync(join(dir, 'kalfa.findings.json'))).toBe(false);
    expect(existsSync(join(dir, 'docs', 'review'))).toBe(false);
    expect(read('kalfa.plan.json')).toBe(planBefore);
  };

  it('fails on a truncated review artifact, naming it, and writes nothing', () => {
    write(`${attempt('T1', 2)}/review.findings.json`, '{ "findings": [ { "severity": "major", "summ');
    const before = read('kalfa.plan.json');
    const { code, out } = run();
    expect(code).toBe(1);
    expect(out).toContain(`${t1} is not valid JSON`);
    expectNothingWritten(before);
  });

  it('does not fall back to an earlier attempt when the latest review is unreadable', () => {
    write(`${attempt('T1', 2)}/review.findings.json`, '');
    expect(() => readRunFindings(dir, RUN)).toThrow(t1);
  });

  it('fails on a review artifact with no findings list, and writes nothing', () => {
    write(`${attempt('T1', 2)}/review.findings.json`, { discarded: [] });
    const before = read('kalfa.plan.json');
    const { code, out } = run();
    expect(code).toBe(1);
    expect(out).toContain(`${t1} has no "findings" list`);
    expectNothingWritten(before);
  });

  it('still reads an empty findings list as no findings', () => {
    write(`${attempt('T1', 2)}/review.findings.json`, { findings: [] });
    const { findings } = readRunFindings(dir, RUN);
    expect(findings.filter((f) => f.task === 'T1')).toEqual([]);
  });
});

describe('kalfa followup: the findings document', () => {
  it('lists the open findings of the run, by task', () => {
    const { out } = run();
    const doc = read(`docs/review/findings-${RUN}.md`);
    expect(doc).toContain(`# Open review findings: run ${RUN}`);
    expect(doc).toContain('4 open finding(s): 0 blocker, 2 major, 2 minor.');
    expect(doc).toContain('## T1');
    expect(doc).toContain('## T3');
    expect(doc).toContain(`- **major** \`src/runner/lanes.ts:42\`: Lane landing contradicts ADR 0009`);
    expect(doc).toContain(`(\`${RUN}:T3:1\`)`);
    expect(out).toContain(`wrote docs/review/findings-${RUN}.md`);
  });
});

describe('kalfa followup: the plan', () => {
  it('writes a valid plan with parentRunId, one task per source area, chained on shared files', () => {
    const { out } = run();
    const { plan } = loadPlan(dir, 'kalfa.plan.json');
    expect(plan.parentRunId).toBe(RUN);

    expect(plan.tasks.map((t) => [t.id, t.title])).toEqual([
      ['F1.1', 'Review findings in src/cli (1)'],
      ['F1.2', 'Review findings in src/runner (2)'],
      ['F1.3', 'Review findings in findings without a file (1)'],
    ]);
    const [cli, runner, nofile] = plan.tasks;
    // The src/cli finding names src/runner/lanes.ts, which the src/runner task owns.
    expect(cli!.files).toEqual(['src/cli/main.ts', 'src/runner/lanes.ts']);
    // The cited decision record is not a file the fix edits.
    expect(runner!.files).toEqual(['src/runner/lanes.ts', 'src/runner/runner.ts']);
    expect(cli!.deps).toEqual([]);
    expect(runner!.deps).toEqual(['F1.1']);
    expect(nofile!.deps).toEqual([]);
    expect(nofile!.files).toEqual([]);

    expect(runner!.details).toContain(`[${RUN}:T1:1] major src/runner/lanes.ts:42: Lane landing contradicts ADR 0009`);
    expect(runner!.details).toContain('Verify the claim');
    expect(runner!.details).toContain('regression test on the real code path');
    expect(runner!.details).toContain('reject it with an ADR');
    expect(runner!.details).toContain('Never weaken or delete an existing assertion');
    expect(runner!.details).toContain('"fixed" and its "test"');
    expect(runner!.details).toContain('"rejected" and its "adr"');

    expect(out).toContain('0 blocker, 2 major, 2 minor');
    expect(out).toContain('F1.2: Review findings in src/runner (2) (after F1.1)');
    expect(out).toContain('kalfa validate');
    expect(out).toContain('git commit');
    expect(out).toContain('kalfa run');
  });

  it('groups by the first two directory segments', () => {
    expect(sourceArea('crates/tohum-proto/src/frame.rs')).toBe('crates/tohum-proto');
    expect(sourceArea('src/runner/lanes.ts')).toBe('src/runner');
    expect(sourceArea('src/main.ts')).toBe('src');
    expect(sourceArea('README.md')).toBe('.');
    expect(sourceArea(undefined)).toBe('(no file)');
  });

  it('chains every later task that lists a file onto the last earlier one that did', () => {
    const entry = (id: string, file: string, message = 'x'): LedgerEntry => ({
      id, round: 1, runId: 'r', task: 'T', severity: 'major', file, message, status: 'open',
    });
    const plan = buildFollowupPlan('r', 1, [
      entry('a', 'a/x/1.ts', 'also touches shared/lib/util.ts'),
      entry('b', 'b/y/2.ts', 'and shared/lib/util.ts'),
      entry('c', 'shared/lib/util.ts'),
    ])!;
    expect(plan.tasks.map((t) => [t.id, t.deps])).toEqual([
      ['F1.1', []],
      ['F1.2', ['F1.1']],
      ['F1.3', ['F1.2']],
    ]);
    expect(buildFollowupPlan('r', 1, [])).toBeUndefined();
  });

  it('does not chain areas that merely cite the same decision record', () => {
    const entry = (id: string, file: string, message: string): LedgerEntry => ({
      id, round: 1, runId: 'r', task: 'T', severity: 'major', file, message, status: 'open',
    });
    const plan = buildFollowupPlan('r', 1, [
      entry('a', 'a/x/1.ts', 'contradicts docs/adr/0007-cache.md'),
      entry('b', 'b/y/2.ts', 'also see docs/adr/0007-cache.md'),
    ])!;
    expect(plan.tasks.map((t) => t.deps)).toEqual([[], []]);
    expect(plan.tasks.flatMap((t) => t.files)).toEqual(['a/x/1.ts', 'b/y/2.ts']);
  });

  it('tells the operator to start a new run when the followed-up run never finished', () => {
    write('.kalfa/state.json', state(RUN, { finishedAt: undefined }));
    expect(run().out).toContain('kalfa run --new');
    write('.kalfa/state.json', state());
    expect(run().out).not.toContain('--new');
  });

  it('refuses an existing plan without --force, and writes nothing at all', () => {
    const before = read('kalfa.plan.json');
    const { code, out } = run({ force: false });
    expect(code).toBe(1);
    expect(out).toContain('kalfa.plan.json already exists');
    expect(out).toContain('--force');
    expect(read('kalfa.plan.json')).toBe(before);
    expect(existsSync(join(dir, 'kalfa.findings.json'))).toBe(false);
    expect(existsSync(join(dir, 'docs', 'review'))).toBe(false);
  });

  it('leaves an existing ledger and findings list untouched when it refuses', () => {
    expect(run().code).toBe(0);
    // A later review attempt adds a finding the ledger does not have yet.
    write(`${attempt('T3', 2)}/review.findings.json`, { findings: [{ severity: 'major', summary: 'new one', file: 'docs/x/y.md' }] });
    const files = ['kalfa.findings.json', `docs/review/findings-${RUN}.md`, 'kalfa.plan.json'];
    const before = files.map(read);

    expect(run({ force: false }).code).toBe(1);
    expect(files.map(read)).toEqual(before);
  });

  it('has no other test: it refuses its own earlier output for the same run, and a plan that does not parse', () => {
    expect(run().code).toBe(0);
    expect(loadPlan(dir, 'kalfa.plan.json').plan.parentRunId).toBe(RUN);
    expect(run({ force: false }).code).toBe(1);

    write('kalfa.plan.json', 'not json');
    expect(run({ force: false }).code).toBe(1);
    expect(read('kalfa.plan.json')).toBe('not json');
  });

  it('overwrites an existing plan with --force', () => {
    write('kalfa.plan.json', { version: 1, goal: 'something else', tasks: [{ id: 'X1', title: 'other work' }] });
    expect(run({ force: true }).code).toBe(0);
    expect(loadPlan(dir, 'kalfa.plan.json').plan.parentRunId).toBe(RUN);
    expect(existsSync(join(dir, 'kalfa.findings.json'))).toBe(true);
    expect(existsSync(join(dir, `docs/review/findings-${RUN}.md`))).toBe(true);
  });

  it('writes when there is no plan file, without --force', () => {
    rmSync(join(dir, 'kalfa.plan.json'));
    expect(run({ force: false }).code).toBe(0);
    expect(loadPlan(dir, 'kalfa.plan.json').plan.parentRunId).toBe(RUN);
  });

  it('leaves the plan alone when nothing is open', () => {
    run();
    const ledger = JSON.parse(read('kalfa.findings.json')) as Ledger;
    for (const f of ledger.findings) {
      f.status = 'rejected';
      f.adr = '0009';
    }
    write('kalfa.findings.json', ledger);
    const plan = read('kalfa.plan.json');

    const { code, out } = run();
    expect(code).toBe(0);
    expect(out).toContain('no open findings');
    expect(read('kalfa.plan.json')).toBe(plan);
    expect(read(`docs/review/findings-${RUN}.md`)).toContain('No open findings.');
  });
});

describe('kalfa followup: choosing the run', () => {
  it('follows up a named run that is not the one in state.json', () => {
    write('.kalfa/state.json', state('20261202-090000'));
    mkdirSync(join(dir, '.kalfa', 'runs', '20261202-090000'), { recursive: true });
    expect(run({ runId: RUN }).code).toBe(0);
    expect(readLedger(dir).findings.every((f) => f.runId === RUN)).toBe(true);
  });

  it('defaults to the newest run directory when there is no state', () => {
    rmSync(join(dir, '.kalfa', 'state.json'));
    mkdirSync(join(dir, '.kalfa', 'runs', '20261101-000000'), { recursive: true });
    expect(run().code).toBe(0);
    expect(readLedger(dir).findings[0]!.runId).toBe(RUN);
  });

  it('fails on a run that does not exist, without creating it', () => {
    const { code, out } = run({ runId: 'nope' });
    expect(code).toBe(1);
    expect(out).toContain('no run nope');
    expect(existsSync(join(dir, '.kalfa', 'runs', 'nope'))).toBe(false);
    expect(existsSync(join(dir, 'kalfa.findings.json'))).toBe(false);
  });

  it('fails when nothing has run', () => {
    rmSync(join(dir, '.kalfa'), { recursive: true });
    const { code, out } = run();
    expect(code).toBe(1);
    expect(out).toContain('no run to follow up');
  });
});

describe('the renumber map', () => {
  it('is read from decision.json when the journal has none', () => {
    rmSync(join(dir, '.kalfa', 'journal.jsonl'));
    write(`${attempt('T1', 2)}/decision.json`, {
      adrsRenumbered: [{ from: '0007-cache.md', to: '0011-cache.md' }],
    });
    expect(renumberMapFor(dir, RUN, 'T1', 2)).toEqual([{ from: '0007-cache.md', to: '0011-cache.md' }]);
    const { findings } = readRunFindings(dir, RUN);
    expect(findings[0]!.message).toBe('Lane landing contradicts ADR 0011 (see docs/adr/0011-cache.md)');
  });

  it('ignores renumberings recorded for earlier attempts than the reviewed one', () => {
    write('.kalfa/journal.jsonl', `${JSON.stringify({ runId: RUN, type: 'adrs_renumbered', taskId: 'T1', attempt: 1, renumbered: [{ from: '0007-cache.md', to: '0008-cache.md' }] })}\n`);
    expect(renumberMapFor(dir, RUN, 'T1', 2)).toEqual([]);
    expect(readRunFindings(dir, RUN).findings[0]!.message).toContain('ADR 0007');
  });

  it('dedupes a map recorded in both the journal and decision.json', () => {
    write(`${attempt('T1', 2)}/decision.json`, { adrsRenumbered: [{ from: '0007-cache.md', to: '0009-cache.md' }] });
    expect(renumberMapFor(dir, RUN, 'T1', 2)).toEqual([{ from: '0007-cache.md', to: '0009-cache.md' }]);
  });
});

describe('rounds', () => {
  it('is one past the parent named by the run plan', () => {
    const parent: LedgerEntry = {
      id: 'parent:T1:1', round: 2, runId: 'parent', task: 'T1', severity: 'major', message: 'm', status: 'fixed',
    };
    write('kalfa.findings.json', { version: 1, findings: [parent] });
    // The run executed a follow-up plan of `parent`, so that is what it saved.
    write('kalfa.plan.json', { ...RUN_PLAN, parentRunId: 'parent' });
    expect(run().code).toBe(0);
    const ledger = readLedger(dir);
    expect(ledger.findings[0]).toEqual(parent);
    expect(ledger.findings.slice(1).every((f) => f.round === 3)).toBe(true);
    expect(loadPlan(dir, 'kalfa.plan.json').plan.tasks[0]!.id).toBe('F3.1');
  });

  it('keeps a run in the round it was given, and defaults to 1', () => {
    const ledger: Ledger = {
      version: 1,
      findings: [{ id: 'r:T:1', round: 4, runId: 'r', task: 'T', severity: 'minor', message: 'm', status: 'open' }],
    };
    expect(roundFor(ledger, 'r', 'whatever')).toBe(4);
    expect(roundFor(ledger, 'new', 'r')).toBe(5);
    expect(roundFor(ledger, 'new', 'unknown')).toBe(1);
    expect(roundFor(ledger, 'new')).toBe(1);
  });

  it('merging never replaces an entry it already has', () => {
    const existing: Ledger = {
      version: 1,
      findings: [{ id: 'r:T:1', round: 1, runId: 'r', task: 'T', severity: 'minor', message: 'm', status: 'rejected', adr: '0003' }],
    };
    const { ledger, added } = mergeIntoLedger(existing, [
      { ...existing.findings[0]!, status: 'open', adr: undefined },
      { id: 'r:T:2', round: 1, runId: 'r', task: 'T', severity: 'major', message: 'n', status: 'open' },
    ]);
    expect(added.map((f) => f.id)).toEqual(['r:T:2']);
    expect(ledger.findings[0]).toEqual(existing.findings[0]);
  });
});

describe('plan schema: parentRunId', () => {
  it('accepts an optional parentRunId, and old plans still load', () => {
    expect(PlanSchema.parse({ ...RUN_PLAN, parentRunId: RUN }).parentRunId).toBe(RUN);
    const old = PlanSchema.parse(RUN_PLAN);
    expect(old.parentRunId).toBeUndefined();
    expect(PlanSchema.safeParse({ ...RUN_PLAN, parentRunId: '' }).success).toBe(false);
  });

  it('survives a mid-run revision of a follow-up plan', () => {
    const plan = PlanSchema.parse({
      version: 1,
      goal: 'g',
      parentRunId: RUN,
      tasks: [
        { id: 'T1', title: 'one' },
        { id: 'T2', title: 'two', deps: ['T1'] },
      ],
    });
    const input: ReplanInput = {
      plan,
      trigger: plan.tasks[1]!,
      reason: 'no attempt passed',
      done: [{ id: 'T1', title: 'one', commit: 'abc12345' }],
      settled: [],
      usedIds: ['T1', 'T2'],
    };
    const result = validateRevision(input, {
      tasks: [{ id: 'T2b', title: 'two, smaller', deps: ['T1'] }],
      changes: [{ kind: 'rewrite', task: 'T2', into: ['T2b'], why: 'too big' }],
    });
    expect(result.ok).toBe(true);
    if (result.ok) expect(result.revision.plan.parentRunId).toBe(RUN);
  });
});

/**
 * W5. Follow-up rounds did not converge, and nothing told the operator when
 * to stop.
 */
describe('W5: the round cap', () => {
  const parentEntry = (round: number, extra: Partial<LedgerEntry> = {}): LedgerEntry => ({
    id: 'parent:T9:1',
    round,
    runId: 'parent',
    task: 'T9',
    severity: 'major',
    file: 'src/plan/deps.ts',
    line: 3,
    message: 'parent finding still open',
    status: 'open',
    ...extra,
  });
  /** This run executed a follow-up plan of `parent`, which is in the ledger at `round`. */
  const followingParentAt = (round: number): void => {
    write('kalfa.findings.json', { version: 1, findings: [parentEntry(round)] });
    write('kalfa.plan.json', { ...RUN_PLAN, parentRunId: 'parent' });
  };

  it('defaults policy.max_followup_rounds to 3', () => {
    expect(PolicySchema.parse({}).max_followup_rounds).toBe(3);
    expect(PolicySchema.parse({ max_followup_rounds: 5 }).max_followup_rounds).toBe(5);
    expect(PolicySchema.safeParse({ max_followup_rounds: 0 }).success).toBe(false);
  });

  it('plans round 3 under the default cap', () => {
    followingParentAt(2);
    const { code, out } = run();
    expect(code).toBe(0);
    expect(out).toContain('round 3');
    expect(loadPlan(dir, 'kalfa.plan.json').plan.tasks[0]!.id).toBe('F3.1');
  });

  it('refuses round 4 under the default cap, even with --force, and writes nothing', () => {
    followingParentAt(3);
    const before = { ledger: read('kalfa.findings.json'), plan: read('kalfa.plan.json') };
    const { code, out } = run({ force: true });
    expect(code).toBe(1);
    expect(out).toContain('round 4, past policy.max_followup_rounds (3)');
    expect(read('kalfa.findings.json')).toBe(before.ledger);
    expect(read('kalfa.plan.json')).toBe(before.plan);
    expect(existsSync(join(dir, 'docs', 'review'))).toBe(false);
  });

  it('prints the open findings as residual risk, this run\'s included, and not handled ones', () => {
    write('kalfa.findings.json', {
      version: 1,
      findings: [
        parentEntry(3),
        parentEntry(3, { id: 'parent:T9:2', message: 'handled long ago', status: 'fixed', test: 't' }),
      ],
    });
    write('kalfa.plan.json', { ...RUN_PLAN, parentRunId: 'parent' });
    const { code, out } = run({ force: false });
    expect(code).toBe(1);
    // Refused for the cap, not for the plan file that is in place.
    expect(out).not.toContain('already exists');
    expect(out).toContain('residual risk: 5 open finding(s) (0 blocker, 3 major, 2 minor)');
    expect(out).toContain('[parent:T9:1] major src/plan/deps.ts:3: parent finding still open');
    expect(out).toContain(`[${RUN}:T1:1] major src/runner/lanes.ts:42`);
    expect(out).toContain(`[${RUN}:T3:1] minor: README never mentions followup`);
    expect(out).not.toContain('handled long ago');
  });

  it('takes the cap from the option', () => {
    followingParentAt(3);
    expect(run({ maxFollowupRounds: 4 }).code).toBe(0);
    expect(loadPlan(dir, 'kalfa.plan.json').plan.tasks[0]!.id).toBe('F4.1');

    followingParentAt(1);
    const { code, out } = run({ maxFollowupRounds: 1 });
    expect(code).toBe(1);
    expect(out).toContain('round 2, past policy.max_followup_rounds (1)');
  });
});

describe('W5: reopened findings', () => {
  /** A rejected finding from an earlier round, in the file the fixture's T1:1 names (line 42, cites ADR 0009). */
  const rejected = (extra: Partial<LedgerEntry> = {}): LedgerEntry => ({
    id: 'old:T1:1',
    round: 1,
    runId: 'old',
    task: 'T1',
    severity: 'major',
    file: 'src/runner/lanes.ts',
    line: 400,
    message: 'lanes land out of order',
    status: 'rejected',
    adr: '0004',
    ...extra,
  });
  const reopensOf = (id: string): string | undefined =>
    readLedger(dir).findings.find((f) => f.id === id)?.reopens;

  it('tags a finding within 15 lines of a rejected one in the same file', () => {
    write('kalfa.findings.json', { version: 1, findings: [rejected({ line: 57 })] });
    expect(run().code).toBe(0);
    expect(reopensOf(`${RUN}:T1:1`)).toBe('old:T1:1');
    // The other finding in the same file is 50 lines away.
    expect(reopensOf(`${RUN}:T1:3`)).toBeUndefined();
  });

  it('does not tag one 16 lines away', () => {
    write('kalfa.findings.json', { version: 1, findings: [rejected({ line: 58 })] });
    expect(run().code).toBe(0);
    expect(reopensOf(`${RUN}:T1:1`)).toBeUndefined();
  });

  it('tags a finding in the same file that cites the rejected entry\'s ADR, at any distance', () => {
    write('kalfa.findings.json', { version: 1, findings: [rejected({ adr: '0009' })] });
    expect(run().code).toBe(0);
    expect(reopensOf(`${RUN}:T1:1`)).toBe('old:T1:1');
  });

  it('does not tag on an ADR cited from a different file, or on an entry that is not rejected', () => {
    write('kalfa.findings.json', {
      version: 1,
      findings: [
        rejected({ id: 'old:T1:1', file: 'src/runner/other.ts', adr: '0009' }),
        rejected({ id: 'old:T1:2', line: 42, status: 'fixed', adr: undefined, test: 't' }),
        rejected({ id: 'old:T1:3', line: 42, status: 'open', adr: undefined }),
      ],
    });
    expect(run().code).toBe(0);
    expect(reopensOf(`${RUN}:T1:1`)).toBeUndefined();
  });

  it('matches ADR citations as references only, and takes the first qualifying entry', () => {
    const ledger: Ledger = {
      version: 1,
      findings: [
        rejected({ id: 'a', adr: '0012' }),
        rejected({ id: 'b', adr: '12' }),
        rejected({ id: 'c', line: 10 }),
      ],
    };
    const finding = { file: 'src/runner/lanes.ts', message: 'see line 0012 of the table' };
    expect(reopenedEntry(ledger, finding)).toBeUndefined();
    expect(reopenedEntry(ledger, { ...finding, message: 'contradicts ADR-0012' })?.id).toBe('a');
    expect(reopenedEntry(ledger, { ...finding, message: 'x', suggestion: 'per docs/adr/0012-lanes.md' })?.id).toBe('a');
    expect(reopenedEntry(ledger, { ...finding, line: 1 })?.id).toBe('c');
    expect(reopenedEntry(ledger, { message: 'ADR 0012', line: 400 })).toBeUndefined();
  });

  it('never retags an entry already in the ledger', () => {
    expect(run().code).toBe(0);
    const ledger = readLedger(dir);
    ledger.findings.push(rejected({ line: 40 }));
    write('kalfa.findings.json', ledger);
    expect(run().code).toBe(0);
    expect(reopensOf(`${RUN}:T1:1`)).toBeUndefined();
  });

  it('puts reopened findings in a final "Challenges to earlier decisions" task, and in no other', () => {
    write('kalfa.findings.json', { version: 1, findings: [rejected({ adr: '0009' })] });
    const { out } = run();
    const { plan } = loadPlan(dir, 'kalfa.plan.json');
    expect(plan.tasks.map((t) => [t.id, t.title])).toEqual([
      ['F1.1', 'Review findings in src/cli (1)'],
      ['F1.2', 'Review findings in src/runner (1)'],
      ['F1.3', 'Review findings in findings without a file (1)'],
      ['F1.4', CHALLENGES_TITLE],
    ]);
    const challenges = plan.tasks.at(-1)!;
    for (const task of plan.tasks.slice(0, -1)) expect(task.details).not.toContain(`[${RUN}:T1:1]`);
    expect(challenges.details).toContain(`[${RUN}:T1:1] major src/runner/lanes.ts:42`);
    expect(challenges.details).toContain('reopens: old:T1:1, rejected with ADR 0009');
    expect(challenges.details).toContain('names the record it supersedes');
    expect(challenges.details).toContain('To keep the decision');
    expect(challenges.details).not.toContain(`[${RUN}:T1:3]`);
    // Chained like any other task on the files it shares.
    expect(challenges.files).toEqual(['src/runner/lanes.ts']);
    // src/cli's finding names src/runner/lanes.ts; the src/runner task no longer lists it.
    expect(challenges.deps).toEqual(['F1.1']);
    expect(out).toContain(`F1.4: ${CHALLENGES_TITLE} (after F1.1)`);
  });

  it('is idempotent with reopened findings', () => {
    write('kalfa.findings.json', { version: 1, findings: [rejected({ line: 50 })] });
    expect(run().code).toBe(0);
    const files = ['kalfa.findings.json', `docs/review/findings-${RUN}.md`, 'kalfa.plan.json'];
    const first = files.map(read);
    expect(run().code).toBe(0);
    expect(files.map(read)).toEqual(first);
  });

  it('adds no challenges task when nothing reopens', () => {
    const plan = buildFollowupPlan(RUN, 1, [rejected({ status: 'open' })]);
    expect(plan!.tasks.map((t) => t.title)).not.toContain(CHALLENGES_TITLE);
  });
});

describe('W5: the trend line', () => {
  const entry = (id: string, round: number, runId: string, status: LedgerEntry['status']): LedgerEntry => ({
    id,
    round,
    runId,
    task: 'T1',
    severity: 'minor',
    message: id,
    status,
    ...(status === 'fixed' ? { test: 't' } : status === 'rejected' ? { adr: '0001' } : {}),
  });

  it('prints findings and cost per round, earlier rounds counted whatever their status now', () => {
    write('kalfa.findings.json', {
      version: 1,
      findings: [
        entry('p:T1:1', 1, 'p', 'fixed'),
        entry('p:T1:2', 1, 'p', 'rejected'),
        entry('p:T1:3', 1, 'p', 'open'),
      ],
    });
    write('kalfa.plan.json', { ...RUN_PLAN, parentRunId: 'p' });
    // The parent was resumed once: its last run_end carries the cumulative total.
    const journal = read('.kalfa/journal.jsonl');
    write(
      '.kalfa/journal.jsonl',
      journal +
        [
          { at: 'x', runId: 'p', type: 'run_end', costUsd: 20 },
          { at: 'x', runId: 'p', type: 'run_end', costUsd: 51 },
          { at: 'x', runId: RUN, type: 'run_end', costUsd: 99 },
        ]
          .map((e) => JSON.stringify(e))
          .join('\n') +
        '\n',
    );
    // The current run's cost comes from state.json, its tasks and replans.
    const s = state();
    (s['tasks'] as Record<string, { costUsd: number }>)['T1']!.costUsd = 10;
    (s['tasks'] as Record<string, { costUsd: number }>)['T2']!.costUsd = 2.25;
    s['replans'] = [{ revision: 1, at: 'x', trigger: { id: 'T3', title: 'docs' }, outcome: 'revised', costUsd: 0.25 }];
    write('.kalfa/state.json', s);

    const { code, out } = run();
    expect(code).toBe(0);
    expect(out).toContain('trend: round 1: 3 findings $51.00 · round 2: 4 findings $12.50');
  });

  it('prints $? for a round whose cost nothing records, and counts a run with no findings', () => {
    for (const task of ['T1', 'T2', 'T3']) {
      rmSync(join(dir, `.kalfa/runs/${RUN}/artifacts/${task}`), { recursive: true, force: true });
    }
    write('kalfa.findings.json', { version: 1, findings: [entry('gone:T1:1', 1, 'gone', 'fixed')] });
    write('kalfa.plan.json', { ...RUN_PLAN, parentRunId: 'gone' });
    const { code, out } = run();
    expect(code).toBe(0);
    expect(out).toContain('trend: round 1: 1 findings $? · round 2: 0 findings $0.00');
  });

  it('is printed when the cap refuses too', () => {
    write('kalfa.findings.json', { version: 1, findings: [entry('p:T1:1', 3, 'p', 'open')] });
    write('kalfa.plan.json', { ...RUN_PLAN, parentRunId: 'p' });
    const { code, out } = run();
    expect(code).toBe(1);
    expect(out).toContain('trend: round 3: 1 findings $? · round 4: 4 findings $0.00');
  });
});

describe('W5: the cap from kalfa.yaml', () => {
  const config = (policy: string): void =>
    write('kalfa.yaml', `agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n${policy}`);

  it('is the default without a config file, or without the field', () => {
    expect(maxFollowupRoundsFor(dir)).toBe(3);
    config('');
    expect(maxFollowupRoundsFor(dir)).toBe(3);
  });

  it('reads policy.max_followup_rounds, and fails on an invalid config', () => {
    config('  max_followup_rounds: 1\n');
    expect(maxFollowupRoundsFor(dir)).toBe(1);
    config('  max_followup_rounds: 0\n');
    expect(() => maxFollowupRoundsFor(dir)).toThrow(/max_followup_rounds/);
  });

  it('makes followup refuse a round past the configured cap', () => {
    write('kalfa.findings.json', {
      version: 1,
      findings: [{ id: 'p:T1:1', round: 1, runId: 'p', task: 'T1', severity: 'minor', message: 'm', status: 'open' }],
    });
    write('kalfa.plan.json', { ...RUN_PLAN, parentRunId: 'p' });
    config('  max_followup_rounds: 1\n');
    const { code, out } = run({ maxFollowupRounds: maxFollowupRoundsFor(dir) });
    expect(code).toBe(1);
    expect(out).toContain('round 2, past policy.max_followup_rounds (1)');
  });
});

describe('A1: follow-up task sizes', () => {
  const config = (policy = ''): void =>
    write('kalfa.yaml', `agents:\n  builder:\n    provider: claude\npolicy:\n  review: false\n${policy}`);

  it('packs 30 findings across nine files in path order and keeps an oversized file together', () => {
    const files = ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i'].map((name) => `src/panel/${name}.ts`);
    const counts = [2, 4, 3, 8, 2, 3, 1, 4, 3];
    const findings = files.flatMap((file, index) =>
      Array.from({ length: counts[index]! }, (_, finding) => ({
        severity: 'major',
        file,
        // A text reference to b.ts creates a dependency between the first two parts.
        summary: index === 2 ? `Finding ${finding}, also touches ${files[1]}` : `Finding ${finding}`,
      })),
    ).reverse();
    write(`${attempt('T1', 2)}/review.findings.json`, { findings });

    expect(run().code).toBe(0);
    const { plan } = loadPlan(dir, 'kalfa.plan.json');
    const parts = plan.tasks.filter((task) => task.title.startsWith('Review findings in src/panel'));
    expect(parts.map((task) => [task.id, task.title, task.files, task.deps])).toEqual([
      ['F1.2', 'Review findings in src/panel (part 1 of 6, 6)', files.slice(0, 2), []],
      ['F1.3', 'Review findings in src/panel (part 2 of 6, 3)', files.slice(1, 3), ['F1.2']],
      ['F1.4', 'Review findings in src/panel (part 3 of 6, 8)', files.slice(3, 4), []],
      ['F1.5', 'Review findings in src/panel (part 4 of 6, 6)', files.slice(4, 7), []],
      ['F1.6', 'Review findings in src/panel (part 5 of 6, 4)', files.slice(7, 8), []],
      ['F1.7', 'Review findings in src/panel (part 6 of 6, 3)', files.slice(8), []],
    ]);

    const idsByPart = parts.map((task) =>
      [...task.details.matchAll(/^- \[([^\]]+)\]/gm)].map((match) => match[1]),
    );
    expect(idsByPart.map((ids) => ids.length)).toEqual([6, 3, 8, 6, 4, 3]);
    const ledger = readLedger(dir).findings.filter((entry) => entry.task === 'T1');
    expect(idsByPart.flat().sort()).toEqual(ledger.map((entry) => entry.id).sort());
    for (const file of files) {
      const ids = ledger.filter((entry) => entry.file === file).map((entry) => entry.id);
      expect(idsByPart.filter((part) => ids.some((id) => part.includes(id)))).toHaveLength(1);
    }
  });

  it('keeps the existing title at the limit and chunks fileless findings before Challenges', () => {
    const entry = (id: string, file?: string): LedgerEntry => ({
      id, round: 1, runId: RUN, task: 'T1', severity: 'major', ...(file ? { file } : {}), message: 'x', status: 'open',
    });
    const plan = buildFollowupPlan(RUN, 1, [
      entry('a', 'src/panel/a.ts'),
      entry('b', 'src/panel/b.ts'),
      entry('without-file-1'),
      entry('without-file-2'),
      entry('without-file-3'),
      { ...entry('challenge-1', 'src/panel/a.ts'), reopens: 'old-1' },
      { ...entry('challenge-2', 'src/panel/a.ts'), reopens: 'old-2' },
      { ...entry('challenge-3', 'src/panel/a.ts'), reopens: 'old-3' },
    ], [], 2)!;
    expect(plan.tasks.map((task) => task.title)).toEqual([
      'Review findings in src/panel (2)',
      'Review findings in findings without a file (part 1 of 2, 2)',
      'Review findings in findings without a file (part 2 of 2, 1)',
      CHALLENGES_TITLE,
    ]);
    expect(plan.tasks[1]!.details).toContain('[without-file-1]');
    expect(plan.tasks[1]!.details).toContain('[without-file-2]');
    expect(plan.tasks[2]!.details).toContain('[without-file-3]');
    expect(plan.tasks[3]!.deps).toEqual(['F1.1']);
    expect(plan.tasks[3]!.details).toContain('[challenge-3]');
  });

  it('plans every finding when a source directory is named (no file)', () => {
    write(`${attempt('T1', 2)}/review.findings.json`, {
      findings: [
        { severity: 'major', summary: 'Finding in a directory', file: '(no file)/a.ts' },
        { severity: 'major', summary: 'Finding without a file' },
      ],
    });

    expect(run({ maxFindingsPerTask: 1 }).code).toBe(0);
    const { plan } = loadPlan(dir, 'kalfa.plan.json');
    const idsByTask = plan.tasks.map((task) =>
      [...task.details.matchAll(/^- \[([^\]]+)\]/gm)].map((match) => match[1]),
    );
    expect(idsByTask).toEqual([[`${RUN}:T1:1`], [`${RUN}:T2:1`], [`${RUN}:T1:2`], [`${RUN}:T3:1`]]);
    expect(plan.tasks[0]!.files).toEqual(['(no file)/a.ts']);
    expect(plan.tasks[2]!.files).toEqual([]);
  });

  it('keeps alternate spellings of a file in one oversized task and chains mentions', () => {
    write(`${attempt('T1', 2)}/review.findings.json`, {
      findings: [
        { severity: 'major', summary: 'First panel finding', file: 'src/panel/a.ts' },
        { severity: 'major', summary: 'Second panel finding', file: 'src/panel/./a.ts' },
      ],
    });
    write(`${attempt('T2', 10)}/review.findings.json`, {
      findings: [
        { severity: 'major', summary: 'Also touches src/panel/./a.ts', file: 'src/cli/main.ts' },
      ],
    });

    expect(run({ maxFindingsPerTask: 1 }).code).toBe(0);
    const { plan } = loadPlan(dir, 'kalfa.plan.json');
    const [mention, panel] = plan.tasks;
    expect(plan.tasks).toHaveLength(3);
    expect(mention!.files).toEqual(['src/cli/main.ts', 'src/panel/a.ts']);
    expect(panel!.title).toBe('Review findings in src/panel (2)');
    expect(panel!.details).toContain(`[${RUN}:T1:1]`);
    expect(panel!.details).toContain(`[${RUN}:T1:2]`);
    expect(panel!.files).toEqual(['src/panel/a.ts']);
    expect(panel!.deps).toEqual([mention!.id]);
  });

  it('defaults an existing config to 6 and rejects values below one or fractional values', () => {
    config();
    expect(loadConfig(dir).config.policy.followup_max_findings_per_task).toBe(6);
    for (const value of [0, 1.5]) {
      config(`  followup_max_findings_per_task: ${value}\n`);
      expect(() => loadConfig(dir)).toThrow(/policy\.followup_max_findings_per_task/);
    }
  });

  it('uses the configured limit when invoked through the followup command', () => {
    config('  followup_max_findings_per_task: 1\n');
    const cwd = vi.spyOn(process, 'cwd').mockReturnValue(dir);
    const stdout = vi.spyOn(process.stdout, 'write').mockReturnValue(true);
    const exitCode = process.exitCode;
    try {
      buildProgram().parse(['followup', '--force'], { from: 'user' });
      expect(process.exitCode).toBe(0);
      const { plan } = loadPlan(dir, 'kalfa.plan.json');
      expect(plan.tasks.map((task) => task.title)).toEqual([
        'Review findings in src/cli (1)',
        'Review findings in src/runner (part 1 of 2, 1)',
        'Review findings in src/runner (part 2 of 2, 1)',
        'Review findings in findings without a file (1)',
      ]);
      expect(stdout.mock.calls.map(([chunk]) => chunk).join('')).toContain(
        '  F1.2: Review findings in src/runner (part 1 of 2, 1) (after F1.1)',
      );
    } finally {
      cwd.mockRestore();
      stdout.mockRestore();
      process.exitCode = exitCode;
    }
  });
});

describe('C2.3: ids across a run that was followed up before it finished', () => {
  it('keeps the final attempt\'s first finding when an earlier follow-up recorded attempt 1 under the same position', () => {
    // Follow-up after attempt 1 of T1, while the run is unfinished.
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    const running = state();
    delete running['finishedAt'];
    (running['tasks'] as Record<string, Record<string, unknown>>)['T1']!['status'] = 'running';
    write('.kalfa/state.json', running);
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'attempt 1 blocker', file: 'src/runner/a.ts', line: 1 }],
    });
    expect(run().code).toBe(0);
    const first = readLedger(dir);
    expect(first.findings.map((f) => f.id)).toEqual([`${RUN}:T1:1`]);
    // A builder handles it.
    first.findings[0] = { ...first.findings[0]!, status: 'fixed', test: 'tests/a.test.ts > a' };
    write('kalfa.findings.json', first);

    // T1 lands over review on attempt 3.
    write(`${attempt('T1', 2)}/review.findings.json`, { findings: [] });
    write(`${attempt('T1', 3)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'attempt 3 blocker', file: 'src/runner/c.ts', line: 3 }],
    });
    write('.kalfa/state.json', state(RUN, {
      tasks: {
        T1: {
          id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0,
          landedOverReview: { attempts: 3, blockingSeverity: 'blocker', findings: [], evidenceDir: `.kalfa/runs/${RUN}/artifacts/T1` },
        },
      },
    }));
    expect(run().code).toBe(0);

    const ledger = readLedger(dir).findings;
    expect(ledger.map((f) => [f.id, f.message, f.status])).toEqual([
      [`${RUN}:T1:1`, 'attempt 1 blocker', 'fixed'],
      [`${RUN}:T1:a3:1`, 'attempt 3 blocker', 'open'],
    ]);
    expect(ledger[0]!.test).toBe('tests/a.test.ts > a');
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks.flatMap((t) => t.details.match(/\[[^\]]+\]/g) ?? [])).toEqual([`[${RUN}:T1:a3:1]`]);

    const files = ['kalfa.findings.json', `docs/review/findings-${RUN}.md`, 'kalfa.plan.json'];
    const before = files.map(read);
    expect(run().code).toBe(0);
    expect(files.map(read)).toEqual(before);
  });
});

describe('C2.3: ids of a task whose id looks like an attempt segment', () => {
  it('does not duplicate a legacy entry without an attempt when the task id is a2', () => {
    const task = 'a2';
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write('.kalfa/state.json', state(RUN, {
      tasks: { [task]: { id: task, status: 'done', attempts: [], costUsd: 0, durationMs: 0 } },
    }));
    write(`.kalfa/runs/${RUN}/artifacts/${task}/1/review.findings.json`, {
      findings: [{ severity: 'major', summary: 'only finding', file: 'src/a.ts', line: 1 }],
    });
    // Written before entries recorded their attempt.
    write('kalfa.findings.json', {
      version: 1,
      findings: [{
        id: `${RUN}:${task}:1`, round: 1, runId: RUN, task, severity: 'major',
        file: 'src/a.ts', line: 1, message: 'only finding', status: 'fixed', test: 'tests/a.test.ts > a',
      }],
    });
    expect(run().code).toBe(0);
    expect(readLedger(dir).findings.map((f) => f.id)).toEqual([`${RUN}:${task}:1`]);
  });
});

describe('C2.3: an archived run with an unreadable current state', () => {
  const archived = (): void => {
    write(`.kalfa/runs/${RUN}/state.json`, state(RUN, {
      tasks: {
        T1: {
          id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0,
          landedOverReview: { attempts: 2, blockingSeverity: 'blocker', findings: [], evidenceDir: `.kalfa/runs/${RUN}/artifacts/T1` },
        },
      },
    }));
  };

  const followsUpFromArchive = (current: unknown): void => {
    archived();
    write('.kalfa/state.json', current);
    const result = run({ runId: RUN });
    expect(result.out).not.toMatch(/^kalfa: /m);
    expect(result.code).toBe(0);
    // The attempt-1 blocker is carried only because the archive says T1 landed over review.
    expect(readLedger(dir).findings.map((f) => f.id)).toContain(`${RUN}:T1:a1:1`);
  };

  it('follows up the named run from its archive when state.json is malformed', () => {
    followsUpFromArchive('{ not json');
  });

  it('follows up the named run from its archive when state.json is from an unsupported version', () => {
    followsUpFromArchive({ ...state('20261202-090000'), schemaVersion: 99 });
  });

  it('still fails when state.json is unreadable and the run has no archive', () => {
    write('.kalfa/state.json', '{ not json');
    const result = run({ runId: RUN });
    expect(result.code).toBe(1);
    expect(existsSync(join(dir, 'kalfa.findings.json'))).toBe(false);
  });
});

describe('C2.3: a legacy ledger entry without an attempt, from a follow-up before the run finished', () => {
  it('keeps the final attempt\'s blocker when the attempt-1 entry was recorded without its attempt', () => {
    // A follow-up after attempt 1 of T1, written by a version that did not record attempts.
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'attempt 1 blocker (ADR 0007)', file: 'src/runner/a.ts', line: 1 }],
    });
    write(`${attempt('T1', 2)}/review.findings.json`, { findings: [] });
    write(`${attempt('T1', 3)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'attempt 3 blocker', file: 'src/runner/c.ts', line: 3 }],
    });
    // Landing renumbered the record attempt 1 cited, so its text now reads differently.
    write('.kalfa/journal.jsonl', `${JSON.stringify({ at: 'x', runId: RUN, type: 'adrs_renumbered', taskId: 'T1', attempt: 3, renumbered: [{ from: '0007-cache.md', to: '0009-cache.md' }] })}\n`);
    write('kalfa.findings.json', {
      version: 1,
      findings: [{
        id: `${RUN}:T1:1`, round: 1, runId: RUN, task: 'T1', severity: 'blocker', file: 'src/runner/a.ts', line: 1,
        message: 'attempt 1 blocker (ADR 0007)', status: 'fixed', test: 'tests/a.test.ts > a',
      }],
    });
    // T1 lands over review on attempt 3.
    write('.kalfa/state.json', state(RUN, {
      tasks: {
        T1: {
          id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0,
          landedOverReview: { attempts: 3, blockingSeverity: 'blocker', findings: [], evidenceDir: `.kalfa/runs/${RUN}/artifacts/T1` },
        },
      },
    }));
    expect(run().code).toBe(0);

    const ledger = readLedger(dir).findings;
    expect(ledger.map((f) => [f.id, f.message, f.status])).toEqual([
      [`${RUN}:T1:1`, 'attempt 1 blocker (ADR 0007)', 'fixed'],
      [`${RUN}:T1:a3:1`, 'attempt 3 blocker', 'open'],
    ]);
    expect(ledger[0]!.test).toBe('tests/a.test.ts > a');
    expect(ledger[0]!.attempt).toBeUndefined();
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks.flatMap((t) => t.details.match(/\[[^\]]+\]/g) ?? [])).toEqual([`[${RUN}:T1:a3:1]`]);

    const files = ['kalfa.findings.json', `docs/review/findings-${RUN}.md`, 'kalfa.plan.json'];
    const before = files.map(read);
    expect(run().code).toBe(0);
    expect(files.map(read)).toEqual(before);
  });

  it('keeps both findings when a legacy entry matches no reviewed attempt at its position', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write('.kalfa/state.json', state(RUN, {
      tasks: { T1: { id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0 } },
    }));
    write(`${attempt('T1', 2)}/review.findings.json`, {
      findings: [{ severity: 'major', summary: 'attempt 2 finding', file: 'src/runner/b.ts', line: 2 }],
    });
    write('kalfa.findings.json', {
      version: 1,
      findings: [{
        id: `${RUN}:T1:1`, round: 1, runId: RUN, task: 'T1', severity: 'blocker', file: 'src/runner/a.ts', line: 1,
        message: 'attempt 1 blocker', status: 'rejected', adr: '0001',
      }],
    });
    expect(run().code).toBe(0);
    expect(readLedger(dir).findings.map((f) => [f.id, f.message, f.status])).toEqual([
      [`${RUN}:T1:1`, 'attempt 1 blocker', 'rejected'],
      [`${RUN}:T1:a2:1`, 'attempt 2 finding', 'open'],
    ]);
  });
});

describe('C2.3: a legacy ledger entry whose file has leading dot segments', () => {
  it('does not add the finding again when the entry recorded ././/src/x.ts as .//src/x.ts', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write('.kalfa/state.json', state(RUN, {
      tasks: { T1: { id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0 } },
    }));
    write(`${attempt('T1', 2)}/review.findings.json`, {
      findings: [{ severity: 'major', summary: 'dotted finding', file: '././/src/x.ts', line: 4 }],
    });
    write('kalfa.findings.json', {
      version: 1,
      findings: [{
        id: `${RUN}:T1:1`, round: 1, runId: RUN, task: 'T1', severity: 'major', file: './/src/x.ts', line: 4,
        message: 'dotted finding', status: 'fixed', test: 'tests/x.test.ts > x',
      }],
    });
    expect(run().code).toBe(0);
    expect(readLedger(dir).findings.map((f) => f.id)).toEqual([`${RUN}:T1:1`]);
  });
});

describe('C2.3: a resumed run whose archive predates its landing over review', () => {
  const staleArchive = (): void => {
    // Archived while T1 was still unfinished; autopilot later restored the run and T1 landed over review.
    const running = state();
    (running['tasks'] as Record<string, Record<string, unknown>>)['T1']!['status'] = 'running';
    write(`.kalfa/runs/${RUN}/state.json`, running);
    write('.kalfa/journal.jsonl', `${[
      { at: 'x', runId: RUN, type: 'task_landed_over_review', taskId: 'T1', attempts: 2, findings: [] },
      { at: 'x', runId: RUN, type: 'task_done', taskId: 'T1', attempt: 2, artifactsDir: `.kalfa/runs/${RUN}/artifacts/T1/2` },
    ].map((e) => JSON.stringify(e)).join('\n')}\n`);
  };

  it('refuses the stale archive when state.json is malformed', () => {
    staleArchive();
    write('.kalfa/state.json', '{ not json');
    const result = run({ runId: RUN });
    expect(result.code).toBe(1);
    expect(result.out).toMatch(/runs\/20261201-120000\/state\.json.*T1/);
    expect(existsSync(join(dir, 'kalfa.findings.json'))).toBe(false);
  });

  it('refuses the stale archive when state.json is missing', () => {
    staleArchive();
    rmSync(join(dir, '.kalfa/state.json'));
    const result = run({ runId: RUN });
    expect(result.code).toBe(1);
    expect(existsSync(join(dir, 'kalfa.findings.json'))).toBe(false);
  });

  it('accepts an archive that records the landing the journal shows', () => {
    staleArchive();
    write(`.kalfa/runs/${RUN}/state.json`, state(RUN, {
      tasks: {
        T1: {
          id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0,
          landedOverReview: { attempts: 2, blockingSeverity: 'blocker', findings: [], evidenceDir: `.kalfa/runs/${RUN}/artifacts/T1` },
        },
      },
    }));
    write('.kalfa/state.json', '{ not json');
    expect(run({ runId: RUN }).code).toBe(0);
    expect(readLedger(dir).findings.map((f) => f.id)).toContain(`${RUN}:T1:a1:1`);
  });
});

describe('E1.3: a finding path with repeated leading dot segments', () => {
  it('plans ././/src/panel/a.ts and src/panel/a.ts as one file', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [
        { severity: 'major', summary: 'first', file: 'src/panel/a.ts', line: 1 },
        { severity: 'major', summary: 'second', file: '././/src/panel/a.ts', line: 50 },
      ],
    });
    expect(run({ maxFindingsPerTask: 1 }).code).toBe(0);
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks).toHaveLength(1);
    expect(plan.tasks[0]!.details).toContain(`[${RUN}:T1:1]`);
    expect(plan.tasks[0]!.details).toContain(`[${RUN}:T1:2]`);
    expect(plan.tasks[0]!.files).toEqual(['src/panel/a.ts']);
  });
});

describe('F2.5: a legacy ledger entry that differs from the final blocker only by a port number', () => {
  it('adds the final attempt\'s Port 9090 blocker as its own open entry next to the fixed Port 8080 entry', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'Port 8080 bypasses validation', file: 'src/net/a.ts', line: 7 }],
    });
    write(`${attempt('T1', 2)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'Port 9090 bypasses validation', file: 'src/net/a.ts', line: 7 }],
    });
    // A follow-up after attempt 1, written by a version that did not record attempts.
    write('kalfa.findings.json', {
      version: 1,
      findings: [{
        id: `${RUN}:T1:1`, round: 1, runId: RUN, task: 'T1', severity: 'blocker', file: 'src/net/a.ts', line: 7,
        message: 'Port 8080 bypasses validation', status: 'fixed', test: 'tests/a.test.ts > a',
      }],
    });
    write('.kalfa/state.json', state(RUN, {
      tasks: {
        T1: {
          id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0,
          landedOverReview: { attempts: 2, blockingSeverity: 'blocker', findings: [], evidenceDir: `.kalfa/runs/${RUN}/artifacts/T1` },
        },
      },
    }));
    expect(run().code).toBe(0);

    const ledger = readLedger(dir).findings;
    expect(ledger.map((f) => [f.id, f.message, f.status])).toEqual([
      [`${RUN}:T1:1`, 'Port 8080 bypasses validation', 'fixed'],
      [`${RUN}:T1:a2:1`, 'Port 9090 bypasses validation', 'open'],
    ]);
    expect(ledger[0]!.test).toBe('tests/a.test.ts > a');
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks.flatMap((t) => t.details.match(/\[[^\]]+\]/g) ?? [])).toEqual([`[${RUN}:T1:a2:1]`]);
  });
});

describe('F2.5: a finding path that starts with ./ followed by another slash', () => {
  it('plans .//src/panel/a.ts and src/panel/a.ts as one file and never records it as absolute', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [
        { severity: 'major', summary: 'first', file: 'src/panel/a.ts', line: 1 },
        { severity: 'major', summary: 'second', file: './/src/panel/a.ts', line: 50 },
      ],
    });
    expect(run({ maxFindingsPerTask: 1 }).code).toBe(0);
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks).toHaveLength(1);
    expect(plan.tasks[0]!.details).toContain(`[${RUN}:T1:1]`);
    expect(plan.tasks[0]!.details).toContain(`[${RUN}:T1:2]`);
    expect(plan.tasks[0]!.files).toEqual(['src/panel/a.ts']);
    expect(readLedger(dir).findings.map((f) => f.file)).toEqual(['src/panel/a.ts', 'src/panel/a.ts']);
  });
});

describe('F3.3: a rerun over a ledger entry the earlier collector recorded as /src/panel/a.ts', () => {
  it('plans the entry under src/panel/a.ts with its sibling and keeps its id, status and recorded path', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [
        { severity: 'major', summary: 'first', file: 'src/panel/a.ts', line: 1 },
        { severity: 'major', summary: 'second', file: './/src/panel/a.ts', line: 50 },
      ],
    });
    // What the collector before the F2.5 fix wrote for this run.
    const earlier = [
      { id: `${RUN}:T1:1`, round: 1, runId: RUN, task: 'T1', attempt: 1, severity: 'major', file: 'src/panel/a.ts', line: 1, message: 'first', status: 'open' },
      { id: `${RUN}:T1:2`, round: 1, runId: RUN, task: 'T1', attempt: 1, severity: 'major', file: '/src/panel/a.ts', line: 50, message: 'second', status: 'open' },
    ];
    write('kalfa.findings.json', { version: 1, findings: earlier });

    expect(run({ maxFindingsPerTask: 1 }).code).toBe(0);
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks).toHaveLength(1);
    expect(plan.tasks[0]!.details).toContain(`[${RUN}:T1:1]`);
    expect(plan.tasks[0]!.details).toContain(`[${RUN}:T1:2]`);
    expect(plan.tasks[0]!.files).toEqual(['src/panel/a.ts']);
    expect(readLedger(dir).findings.map((f) => [f.id, f.file, f.status])).toEqual([
      [`${RUN}:T1:1`, 'src/panel/a.ts', 'open'],
      [`${RUN}:T1:2`, '/src/panel/a.ts', 'open'],
    ]);
  });
});

describe('F3.3: a rerun over a ledger entry without an attempt that records /src/panel/a.ts', () => {
  it('keeps the entry as the finding instead of adding a qualified duplicate, and plans both findings in one task', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [
        { severity: 'major', summary: 'first', file: 'src/panel/a.ts', line: 1 },
        { severity: 'major', summary: 'second', file: './/src/panel/a.ts', line: 50 },
      ],
    });
    // Written by a version that neither recorded attempts nor read .// correctly.
    write('kalfa.findings.json', {
      version: 1,
      findings: [
        { id: `${RUN}:T1:1`, round: 1, runId: RUN, task: 'T1', severity: 'major', file: 'src/panel/a.ts', line: 1, message: 'first', status: 'open' },
        { id: `${RUN}:T1:2`, round: 1, runId: RUN, task: 'T1', severity: 'major', file: '/src/panel/a.ts', line: 50, message: 'second', status: 'open' },
      ],
    });

    expect(run({ maxFindingsPerTask: 1 }).code).toBe(0);
    expect(readLedger(dir).findings.map((f) => [f.id, f.file, f.status])).toEqual([
      [`${RUN}:T1:1`, 'src/panel/a.ts', 'open'],
      [`${RUN}:T1:2`, '/src/panel/a.ts', 'open'],
    ]);
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks).toHaveLength(1);
    expect(plan.tasks[0]!.files).toEqual(['src/panel/a.ts']);
  });
});

describe('F4.2: a legacy /src/panel/a.ts entry when an earlier attempt reported that absolute path', () => {
  it('keeps the earlier absolute-path finding fixed and gives the final .//src/panel/a.ts finding its own open id', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'Panel leaks state', file: '/src/panel/a.ts', line: 7 }],
    });
    write(`${attempt('T1', 2)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'Panel leaks state', file: './/src/panel/a.ts', line: 7 }],
    });
    // A follow-up after attempt 1, written by a version that did not record attempts.
    write('kalfa.findings.json', {
      version: 1,
      findings: [{
        id: `${RUN}:T1:1`, round: 1, runId: RUN, task: 'T1', severity: 'blocker', file: '/src/panel/a.ts', line: 7,
        message: 'Panel leaks state', status: 'fixed', test: 'tests/a.test.ts > a',
      }],
    });
    write('.kalfa/state.json', state(RUN, {
      tasks: {
        T1: {
          id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0,
          landedOverReview: { attempts: 2, blockingSeverity: 'blocker', findings: [], evidenceDir: `.kalfa/runs/${RUN}/artifacts/T1` },
        },
      },
    }));
    expect(run().code).toBe(0);

    const ledger = readLedger(dir).findings;
    expect(ledger.map((f) => [f.id, f.file, f.status])).toEqual([
      [`${RUN}:T1:1`, '/src/panel/a.ts', 'fixed'],
      [`${RUN}:T1:a2:1`, 'src/panel/a.ts', 'open'],
    ]);
    expect(ledger[0]!.test).toBe('tests/a.test.ts > a');
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks.flatMap((t) => t.details.match(/\[[^\]]+\]/g) ?? [])).toEqual([`[${RUN}:T1:a2:1]`]);
  });
});

describe('F5.2: a legacy /src/panel/a.ts entry that two attempts match only through the legacy reading', () => {
  it('gives the final .//src/panel/a.ts finding its own open id instead of the fixed entry id', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('T1', 1)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'Panel leaks state', file: './/src/panel/a.ts', line: 7 }],
    });
    write(`${attempt('T1', 2)}/review.findings.json`, {
      findings: [{ severity: 'blocker', summary: 'Panel leaks state', file: './/src/panel/a.ts', line: 7 }],
    });
    // Written by a version that neither recorded attempts nor read .// correctly.
    write('kalfa.findings.json', {
      version: 1,
      findings: [{
        id: `${RUN}:T1:1`, round: 1, runId: RUN, task: 'T1', severity: 'blocker', file: '/src/panel/a.ts', line: 7,
        message: 'Panel leaks state', status: 'fixed', test: 'tests/a.test.ts > a',
      }],
    });
    write('.kalfa/state.json', state(RUN, {
      tasks: {
        T1: {
          id: 'T1', status: 'done', attempts: [], costUsd: 0, durationMs: 0,
          landedOverReview: { attempts: 2, blockingSeverity: 'blocker', findings: [], evidenceDir: `.kalfa/runs/${RUN}/artifacts/T1` },
        },
      },
    }));
    expect(run().code).toBe(0);

    const ledger = readLedger(dir).findings;
    expect(ledger[0]!.id).toBe(`${RUN}:T1:1`);
    expect(ledger[0]!.status).toBe('fixed');
    expect(ledger[0]!.test).toBe('tests/a.test.ts > a');
    const final = ledger.find((f) => f.id === `${RUN}:T1:a2:1`);
    expect(final).toMatchObject({ file: 'src/panel/a.ts', status: 'open' });
    const plan = PlanSchema.parse(JSON.parse(read('kalfa.plan.json')));
    expect(plan.tasks.flatMap((t) => t.details.match(/\[[^\]]+\]/g) ?? [])).toContain(`[${RUN}:T1:a2:1]`);
  });
});

describe('F3.3: a task whose id is __proto__', () => {
  it('compares its legacy entry through the task\'s ADR renumber map instead of re-adding it as open', () => {
    rmSync(join(dir, '.kalfa/runs', RUN, 'artifacts'), { recursive: true, force: true });
    write(`${attempt('__proto__', 1)}/review.findings.json`, {
      findings: [{ severity: 'major', summary: 'Lane landing contradicts ADR 0007 (see docs/adr/0007-cache.md)', file: 'src/runner/lanes.ts', line: 42 }],
    });
    write('.kalfa/journal.jsonl', `${JSON.stringify({ at: 'x', runId: RUN, type: 'adrs_renumbered', taskId: '__proto__', attempt: 1, renumbered: [{ from: '0007-cache.md', to: '0009-cache.md' }] })}\n`);
    // Recorded before landing renumbered the record, by a version that did not record attempts.
    write('kalfa.findings.json', {
      version: 1,
      findings: [{
        id: `${RUN}:__proto__:1`, round: 1, runId: RUN, task: '__proto__', severity: 'major', file: 'src/runner/lanes.ts', line: 42,
        message: 'Lane landing contradicts ADR 0007 (see docs/adr/0007-cache.md)', status: 'fixed', adr: '0007',
      }],
    });

    const collected = readRunFindings(dir, RUN);
    expect(Object.keys(collected.renumbered ?? {})).toEqual(['__proto__']);
    expect(Object.prototype).not.toHaveProperty('1');

    expect(run().code).toBe(0);
    expect(readLedger(dir).findings.map((f) => [f.id, f.status])).toEqual([[`${RUN}:__proto__:1`, 'fixed']]);
  });
});
