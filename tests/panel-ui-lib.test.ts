import { describe, expect, it } from 'vitest';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { CATALOG, buildArgv, isDangerous as serverIsDangerous } from '../src/panel/commands.js';
import { createAnsiParser, stripAnsi } from '../internal/panelui/ui/js/lib/ansi.js';
import { formatCost, formatDuration, formatElapsed, formatTime, shortSha } from '../internal/panelui/ui/js/lib/format.js';
import { buildRunModel, mergeEvents, phasesFromEvents, routeSegments, runState } from '../internal/panelui/ui/js/lib/board.js';
import { buildFormModel, collectValues, commandArgv, commandLine, isDangerous } from '../internal/panelui/ui/js/lib/commandline.js';
import { isAtBottom, stickDecision } from '../internal/panelui/ui/js/lib/scroll.js';
import { STATUS, jobStatus, statusInfo } from '../internal/panelui/ui/js/lib/status.js';
import { DEFAULT_VIEW, attemptHash, documentHash, jobHash, parseRoute, routeHash } from '../internal/panelui/ui/js/lib/routes.js';

const UI = fileURLToPath(new URL('../internal/panelui/ui/', import.meta.url));
const LIB = join(UI, 'js', 'lib');

describe('js/lib is pure', () => {
  it('no lib module touches the DOM or imports outside lib', () => {
    for (const name of readdirSync(LIB)) {
      const text = readFileSync(join(LIB, name), 'utf8');
      expect(text, name).not.toMatch(/\b(?:document|window|navigator|EventSource|fetch|localStorage|sessionStorage)\b/);
      for (const m of text.matchAll(/from\s+'([^']+)'/g)) expect(m[1], name).toMatch(/^\.\/[a-z]+\.js$/);
    }
  });

  it('every non-entry module under js/ loads in node (named imports resolve)', async () => {
    const walk = (dir: string): string[] =>
      readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? walk(join(dir, e.name)) : [join(dir, e.name)]));
    const modules = walk(join(UI, 'js')).filter((f) => f.endsWith('.js') && !f.endsWith('main.js'));
    expect(modules.length).toBeGreaterThan(15);
    for (const file of modules) {
      const mod = await import(/* @vite-ignore */ pathToFileURL(file).href);
      expect(Object.keys(mod).length, file).toBeGreaterThan(0);
    }
  });
});

describe('ANSI parser', () => {
  const run = (...chunks: string[]) => {
    const p = createAnsiParser();
    return chunks.flatMap((c) => p.push(c));
  };

  it('turns SGR colour into styled segments and resets', () => {
    const segs = run('a \u001b[31mred\u001b[0m b');
    expect(segs.map((s) => s.text)).toEqual(['a ', 'red', ' b']);
    expect(segs[1]!.style.fg).toBe('red');
    expect(segs[2]!.style.fg).toBeNull();
  });

  it('handles bold, bright, background, 256-colour and truecolour arguments', () => {
    const segs = run('\u001b[1;92mok\u001b[22;39;44m bg\u001b[38;5;208mx\u001b[38;2;1;2;3my');
    expect(segs[0]!.style).toMatchObject({ bold: true, fg: 'green', bright: true });
    expect(segs[1]!.style).toMatchObject({ bold: false, fg: null, bg: 'blue' });
    // 256/truecolour is consumed, not misread as other codes (5 is not blink, 2 is not dim).
    expect(segs.map((s) => s.text).join('')).toBe('ok bgxy');
    expect(segs.every((s) => !s.style.dim)).toBe(true);
  });

  it('strips non-SGR sequences: cursor movement, erase, OSC titles and links', () => {
    expect(stripAnsi('a\u001b[2Kb\u001b[1Gc\u001b]0;title\u0007d\u001b]8;;http://x\u001b\\e\u001b(Bf')).toBe('abcdef');
  });

  it('carries a sequence split across chunks, and the style, to the next chunk', () => {
    const segs = run('x\u001b[3', '2mgreen', ' still');
    expect(segs.map((s) => s.text).join('')).toBe('xgreen still');
    expect(segs.filter((s) => s.text !== 'x').every((s) => s.style.fg === 'green')).toBe(true);
  });

  it('never shows raw escape bytes or control characters, and drops CR', () => {
    const out = stripAnsi('line\r\n\u001b[?25lhidden\u0008\u001b[?25h end');
    expect(out).toBe('line\nhidden end');
    expect(out).not.toMatch(/\u001b/);
  });
});

describe('formatting', () => {
  it('formats durations', () => {
    expect(formatDuration(950)).toBe('950ms');
    expect(formatDuration(12_400)).toBe('12s');
    expect(formatDuration(754_000)).toBe('12m 34s');
    expect(formatDuration(7_380_000)).toBe('2h 03m');
    expect(formatDuration(90_000_000)).toBe('1d 1h');
    expect(formatDuration(-1)).toBe('—');
    expect(formatDuration(undefined)).toBe('—');
  });

  it('formats elapsed from ISO times against a given clock', () => {
    const start = '2026-12-04T10:00:00.000Z';
    expect(formatElapsed(start, Date.parse('2026-12-04T10:05:30.000Z'))).toBe('5m 30s');
    expect(formatElapsed(start, 0, '2026-12-04T11:00:00.000Z')).toBe('1h 00m');
    expect(formatElapsed('nope', 0)).toBe('—');
  });

  it('formats cost with the estimated and incomplete marks', () => {
    expect(formatCost(0)).toBe('$0.00');
    expect(formatCost(1.234)).toBe('$1.23');
    expect(formatCost(1204.5)).toBe('$1,204.50');
    expect(formatCost(0.004)).toBe('$0.004');
    expect(formatCost(3, { estimated: true })).toBe('~$3.00');
    expect(formatCost(3, { incomplete: true })).toBe('$3.00+');
    expect(formatCost(null)).toBe('—');
  });

  it('formats times in a given zone, with the date only when not today', () => {
    const now = Date.parse('2026-12-04T15:00:00.000Z');
    expect(formatTime('2026-12-04T14:02:00.000Z', now, 'UTC')).toBe('14:02');
    expect(formatTime('2026-12-03T14:02:00.000Z', now, 'UTC')).toBe('Thu 3 Dec 14:02');
    expect(formatTime('2026-12-04T23:30:00.000Z', now, 'Europe/Istanbul')).toBe('Sat 5 Dec 02:30');
    expect(formatTime('bad', now, 'UTC')).toBe('—');
    expect(shortSha('0123456789abcdef')).toBe('01234567');
  });
});

describe('status model', () => {
  const sprite = readFileSync(join(UI, 'icons.svg'), 'utf8');
  const icons = new Set([...sprite.matchAll(/<symbol id="([^"]+)"/g)].map((m) => m[1]));

  it('every status the Run view can show has a label and an icon that exists', () => {
    for (const s of ['pending', 'running', 'done', 'blocked', 'skipped', 'live', 'finished', 'died']) {
      const info = STATUS[s as keyof typeof STATUS];
      expect(info, s).toBeDefined();
      expect(info.label.length, s).toBeGreaterThan(0);
      expect(icons.has(info.icon), `${s}: ${info.icon}`).toBe(true);
    }
  });

  it('every status in the model names an icon that exists, and the icons are distinct for run states', () => {
    for (const [s, info] of Object.entries(STATUS)) expect(icons.has(info.icon), `${s}: ${info.icon}`).toBe(true);
    const runIcons = ['pending', 'running', 'done', 'blocked', 'skipped', 'live', 'finished', 'died', 'needs-you', 'none'].map((s) => STATUS[s as keyof typeof STATUS].icon);
    expect(new Set(runIcons).size).toBe(runIcons.length);
  });

  it('icons are authored SVG in one stroke weight, not glyphs', () => {
    for (const m of sprite.matchAll(/<symbol\b[^>]*>/g)) expect(m[0]).toContain('stroke-width="1.5"');
    expect(statusInfo('mystery')).toMatchObject({ label: 'mystery' });
    expect(jobStatus({ status: 'exited', exitCode: 1 })).toBe('failed');
    expect(jobStatus({ status: 'exited', exitCode: 0 })).toBe('exited');
  });
});

const RUN_ID = '20261204-010203';
const ev = (seq: number, event: Record<string, unknown>, description: string | null = `e${seq}`) => ({
  seq,
  event: { at: `2026-12-04T01:0${seq % 10}:00.000Z`, runId: RUN_ID, ...event },
  description,
});

function overview(over: Record<string, unknown> = {}) {
  const tasks = {
    A: { id: 'A', status: 'done', attempts: [{ attempt: 1, outcome: 'passed', agentCostUsd: 0.5, reviewCostUsd: 0.1, durationMs: 1000, gates: [] }], commit: 'abcdef0123456789', costUsd: 0.6, durationMs: 1000 },
    B: { id: 'B', status: 'running', attempts: [], costUsd: 0, durationMs: 0 },
    D: { id: 'D', status: 'blocked', attempts: [{ attempt: 1 }, { attempt: 2 }], reason: 'gates failed twice', protectedPaths: ['tests/a.test.ts'], costUsd: 1, durationMs: 5 },
  };
  const plan = [
    { id: 'A', title: 'First', details: 'd', deps: [], files: [], acceptance: ['a'] },
    { id: 'B', title: 'Second', details: '', deps: ['A'], files: [], acceptance: [] },
    { id: 'C', title: 'Third', details: '', deps: ['B'], files: [], acceptance: [] },
  ];
  return {
    run: { runId: RUN_ID, startedAt: '2026-12-04T01:00:00.000Z', tasks, planPath: 'kalfa.plan.json', schemaVersion: 3 },
    live: true,
    lock: { pid: 42, startedAt: '2026-12-04T01:00:00.000Z' },
    plan: { path: 'kalfa.plan.json', goal: 'Ship the panel', tasks: plan.map((t) => ({ ...t, record: (tasks as Record<string, unknown>)[t.id] ?? null })) },
    counts: { pending: 1, running: 1, done: 1, blocked: 1, skipped: 0 },
    costUsd: 1.6,
    costEstimated: true,
    costIncomplete: false,
    chain: null,
    worktree: null,
    branch: 'kalfa/x',
    repo: { name: 'repo', branch: 'main', head: 'abc' },
    ...over,
  };
}

describe('task board reducer', () => {
  it('derives a running task’s phase from journal events', () => {
    const events = [
      ev(1, { type: 'task_start', taskId: 'B' }),
      ev(2, { type: 'attempt_start', taskId: 'B', attempt: 1 }),
      ev(3, { type: 'phase', taskId: 'B', attempt: 1, phase: 'builder' }),
      ev(4, { type: 'agent_done', taskId: 'B', attempt: 1, phase: 'builder' }),
      ev(5, { type: 'phase', taskId: 'B', attempt: 1, phase: 'gate', detail: 'typecheck' }),
    ];
    const model = buildRunModel(overview(), events, []);
    const b = model.tasks.find((t: { id: string }) => t.id === 'B');
    expect(b.status).toBe('running');
    expect(b.phase).toMatchObject({ stage: 'gates', stageLabel: 'Gates', detail: 'typecheck' });

    const later = [...events, ev(6, { type: 'phase', taskId: 'B', attempt: 1, phase: 'second_opinion' })];
    expect(phasesFromEvents(later).get('B')).toMatchObject({ stage: 'review' });
    const landing = [...later, ev(7, { type: 'phase', taskId: 'B', phase: 'landing' })];
    expect(phasesFromEvents(landing).get('B')).toMatchObject({ stage: 'landing' });
    // An unknown phase still shows, as itself.
    expect(phasesFromEvents([ev(8, { type: 'phase', taskId: 'B', phase: 'new_thing' })]).get('B')).toMatchObject({ stage: 'other', label: 'new thing' });
  });

  it('clears the phase when the task ends, and ignores other runs', () => {
    const events = [ev(1, { type: 'phase', taskId: 'B', phase: 'review' }), ev(2, { type: 'task_done', taskId: 'B' })];
    expect(phasesFromEvents(events).has('B')).toBe(false);
    const other = [{ seq: 1, event: { at: 'x', runId: 'other', type: 'phase', taskId: 'B', phase: 'review' }, description: null }];
    expect(phasesFromEvents(other, RUN_ID).has('B')).toBe(false);
  });

  it('builds the board in execution order with attempts, cost, commit, deps and the tests flag', () => {
    const model = buildRunModel(overview(), [], [{ kind: 'blocked', root: 'worktree', path: 'BLOCKED.md' }]);
    expect(model.tasks.map((t: { id: string }) => t.id)).toEqual(['A', 'B', 'C', 'D']);
    const [a, , c, d] = model.tasks;
    expect(a).toMatchObject({ status: 'done', attemptCount: 1, costUsd: 0.6, commit: 'abcdef0123456789', modifiedTests: false });
    expect(c).toMatchObject({ status: 'pending', deps: ['B'], attemptCount: 0 });
    expect(d).toMatchObject({ status: 'blocked', retired: true, modifiedTests: true, reason: 'gates failed twice' });
    expect(model.goal).toBe('Ship the panel');
    expect(model.needsYou.map((n: { kind: string }) => n.kind)).toEqual(['blocked', 'protected', 'blocked-md']);
    expect(model.canStop).toBe(true);
    expect(model.cost).toMatchObject({ usd: 1.6, estimated: true });
  });

  it('marks a running task interrupted once the run is not live, and the run died', () => {
    const model = buildRunModel(overview({ live: false }), [ev(1, { type: 'phase', taskId: 'B', phase: 'builder' })], []);
    expect(model.state).toBe('died');
    expect(model.canResume).toBe(true);
    expect(model.tasks[1]).toMatchObject({ status: 'interrupted', phase: null });
  });

  it('derives the run state for the indicator', () => {
    expect(runState(null)).toBe('none');
    expect(runState({ run: null })).toBe('none');
    expect(runState({ run: { problem: 'bad json' } })).toBe('problem');
    expect(runState(overview())).toBe('live');
    const finished = overview({ live: false });
    (finished.run as Record<string, unknown>).finishedAt = '2026-12-04T05:00:00.000Z';
    expect(runState(finished)).toBe('needs-you');
    (finished.run as { tasks: Record<string, unknown> }).tasks = { A: { id: 'A', status: 'done', attempts: [] } };
    expect(runState(finished)).toBe('finished');
  });

  it('handles a problem plan and takes the goal from run_start', () => {
    const model = buildRunModel(overview({ plan: { problem: 'invalid' } }), [ev(1, { type: 'run_start', goal: 'From the journal' })], []);
    expect(model.planProblem).toBe('invalid');
    expect(model.goal).toBe('From the journal');
    expect(model.tasks.map((t: { id: string }) => t.id)).toEqual(['A', 'B', 'D']);
  });

  it('merges events by seq and draws the route line', () => {
    expect(mergeEvents([ev(1, {}), ev(3, {})], [ev(2, {}), ev(3, {})]).map((e: { seq: number }) => e.seq)).toEqual([1, 2, 3]);
    const segs = routeSegments([{ status: 'done' }, { status: 'running' }, { status: 'pending' }, { status: 'blocked' }, { status: 'pending' }]);
    expect(segs).toEqual(['travelled', 'current', 'travelled', 'broken', 'ahead']);
  });
});

describe('command line builder', () => {
  const catalog = { commands: CATALOG };
  const forms = buildFormModel(catalog);
  const form = (id: string) => forms.find((f: { id: string }) => f.id === id)!;

  const samples = (f: ReturnType<typeof form>) => {
    const all: Record<string, unknown> = {};
    for (const field of f.fields) {
      if (field.kind === 'boolean') all[field.id] = true;
      else if (field.kind === 'number') all[field.id] = field.min ?? 3;
      else if (field.kind === 'enum') all[field.id] = field.choices[0];
      else if (field.argument) all[field.id] = '-a goal with spaces';
      else all[field.id] = 'some/value.txt';
    }
    return [{}, all, ...f.fields.map((field: { id: string }) => ({ [field.id]: all[field.id] }))];
  };

  it('agrees with the server’s buildArgv and isDangerous for every catalog command', () => {
    for (const c of CATALOG) {
      const f = form(c.id);
      for (const values of samples(f)) {
        let expected: string[] | null = null;
        try {
          expected = buildArgv(c.id, values);
        } catch {
          continue; // e.g. a required goal left out: the server refuses, and so does the form.
        }
        expect(commandArgv(f, values), `${c.id} ${JSON.stringify(values)}`).toEqual(expected);
        expect(isDangerous(f, values), `${c.id} ${JSON.stringify(values)}`).toBe(serverIsDangerous(c.id, values));
      }
    }
  });

  it('builds the displayed command line, quoting what a shell would split', () => {
    expect(commandLine(form('run'), { dryRun: true })).toBe('kalfa run --dry-run');
    expect(commandLine(form('spec'), { goal: "it's a goal" })).toBe(`kalfa spec -- 'it'\\''s a goal'`);
    expect(commandLine(form('stop'), {})).toBe('kalfa stop');
  });

  it('collects typed values from the raw form and reports bad ones', () => {
    const spec = form('spec');
    expect(collectValues(spec, { goal: '', questions: '' }).errors).toEqual({ goal: 'required' });
    const ok = collectValues(spec, { goal: 'Build it', questions: '4', noInterview: true, force: false, model: '' });
    expect(ok).toEqual({ values: { goal: 'Build it', questions: 4, noInterview: true }, errors: {} });
    expect(collectValues(spec, { goal: 'x', questions: '99' }).errors.questions).toMatch(/between 1 and 20/);
    expect(collectValues(spec, { goal: 'x', questions: '2.5' }).errors.questions).toBe('a whole number');
    expect(collectValues(form('run'), { runId: '--force' }).errors.runId).toMatch(/must not start/);
  });

  it('has no command-specific code: a fake command in the catalog gets a full form', () => {
    const fake = {
      id: 'polish',
      description: 'A command the panel has never heard of',
      mutating: false,
      dangerous: { unless: 'gentle' },
      argument: { id: 'goal', required: false, help: 'what to polish' },
      options: [
        { id: 'gentle', flag: '--gentle', kind: 'boolean', default: false, help: 'be gentle' },
        { id: 'level', flag: '--level', kind: 'number', min: 1, max: 5, default: 2, help: 'how hard' },
        { id: 'finish', flag: '--finish', kind: 'enum', choices: ['matte', 'gloss'], help: 'the finish' },
        { id: 'target', flag: '--target', kind: 'string', help: 'what to polish' },
      ],
    };
    const [model] = buildFormModel({ commands: [fake] });
    expect(model.id).toBe('polish');
    expect(model.fields.map((f: { id: string }) => f.id)).toEqual(['gentle', 'level', 'finish', 'target', 'goal']);
    expect(model.fields.find((f: { id: string }) => f.id === 'finish').choices).toEqual(['matte', 'gloss']);
    const { values } = collectValues(model, { gentle: false, level: '4', finish: 'gloss', target: 'brass', goal: 'the knob' });
    expect(commandLine(model, values)).toBe("kalfa polish --level 4 --finish gloss --target brass -- 'the knob'");
    expect(isDangerous(model, values)).toBe(true);
    expect(isDangerous(model, { ...values, gentle: true })).toBe(false);
    // Icon names (icon: 'stop') are artwork, not commands.
    const source = (readFileSync(join(UI, 'js', 'views', 'commands.js'), 'utf8') + readFileSync(join(LIB, 'commandline.js'), 'utf8'))
      .replace(/icon(?::\s*|\(\s*)'[a-z-]+'/g, '');
    for (const c of CATALOG) expect(source, c.id).not.toMatch(new RegExp(`['"\`]${c.id}['"\`]`));
  });

  it('collects a fractional autopilot cost and flags conflicting resume options', () => {
    const auto = form('auto');
    expect(collectValues(auto, { maxCost: '1.25', maxRounds: '0' })).toEqual({
      values: { maxCost: 1.25, maxRounds: 0 }, errors: {},
    });
    expect(collectValues(auto, { resume: true, maxCost: '0' }).errors).toEqual({
      maxCost: 'omitted when --resume is set',
    });
  });
});

describe('scroll stick decision', () => {
  it('sticks at the bottom, offers a jump when scrolled up', () => {
    expect(isAtBottom({ scrollTop: 800, scrollHeight: 1000, clientHeight: 200 })).toBe(true);
    expect(isAtBottom({ scrollTop: 790, scrollHeight: 1000, clientHeight: 200 })).toBe(true);
    expect(stickDecision({ scrollTop: 100, scrollHeight: 1000, clientHeight: 200 })).toEqual({ stick: false, showJump: true });
    expect(stickDecision({ scrollTop: 0, scrollHeight: 100, clientHeight: 200 })).toEqual({ stick: true, showJump: false });
  });
});

describe('routes', () => {
  it('parses and builds hashes; unknown views fall back to run', () => {
    expect(parseRoute('')).toEqual({ view: DEFAULT_VIEW, segments: [] });
    expect(parseRoute('#/nope')).toEqual({ view: 'run', segments: [] });
    expect(parseRoute(jobHash('7'))).toEqual({ view: 'commands', segments: ['job', '7'] });
    expect(parseRoute(attemptHash('r1', 'P4', 2))).toEqual({ view: 'history', segments: ['r1', 'P4', '2'] });
    expect(parseRoute(documentHash('repo', 'docs/adr/0001-x.md'))).toEqual({ view: 'documents', segments: ['repo', 'docs/adr/0001-x.md'] });
    expect(routeHash('commands', 'run')).toBe('#/commands/run');
  });
});
