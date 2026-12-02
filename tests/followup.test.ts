import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { loadPlan } from '../src/config/load.js';
import {
  buildFollowupPlan,
  followup,
  readRunFindings,
  renumberMapFor,
  sourceArea,
} from '../src/followup/followup.js';
import { mergeIntoLedger, readLedger, roundFor, type Ledger, type LedgerEntry } from '../src/followup/ledger.js';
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
function run(opts: { runId?: string; force?: boolean } = {}): { code: number; out: string } {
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
