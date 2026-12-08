import { describe, expect, it } from 'vitest';
import type { Command } from 'commander';
import { buildProgram } from '../src/cli/program.js';
import {
  ArgvError,
  CATALOG,
  EXCLUDED,
  buildArgv,
  findCommand,
  isDangerous,
  type CatalogCommand,
} from '../src/panel/commands.js';

/**
 * Everything in the commander program that the catalog does not account
 * for, and everything in the catalog the program does not have. Only the
 * subcommands are walked: the root program's own `--version` is not a command
 * the panel could run.
 */
function catalogGaps(program: Command): string[] {
  const gaps: string[] = [];
  for (const cmd of program.commands) {
    const name = cmd.name();
    const entry = findCommand(name);
    if (EXCLUDED.some((e) => e.command === name && e.flag === undefined)) {
      if (entry) gaps.push(`${name} is both excluded and catalogued`);
      continue;
    }
    if (!entry) {
      gaps.push(`command ${name} has no catalog entry`);
      continue;
    }
    for (const opt of cmd.options) {
      const flag = opt.long ?? opt.flags;
      const excluded = EXCLUDED.some((e) => e.command === name && e.flag === flag);
      const catalogued = entry.options.find((o) => o.flag === flag);
      if (!excluded && !catalogued) gaps.push(`${name} ${flag} has no catalog entry`);
      if (excluded && catalogued) gaps.push(`${name} ${flag} is both excluded and catalogued`);
      if (!catalogued) continue;
      const takesValue = opt.required || opt.optional;
      if ((catalogued.kind === 'boolean') === takesValue) gaps.push(`${name} ${flag} has the wrong kind`);
      if (catalogued.help !== opt.description) gaps.push(`${name} ${flag} help differs from the CLI`);
      if (!opt.negate && opt.defaultValue !== undefined && String(catalogued.default) !== String(opt.defaultValue)) {
        gaps.push(`${name} ${flag} default differs from the CLI`);
      }
    }
    for (const option of entry.options) {
      if (!cmd.options.some((o) => o.long === option.flag)) gaps.push(`${name} ${option.flag} is not in the CLI`);
    }
    const args = cmd.registeredArguments;
    if (args.length > 1) gaps.push(`${name} takes ${args.length} arguments; the catalog knows one`);
    const arg = args[0];
    if (Boolean(arg) !== Boolean(entry.argument)) gaps.push(`${name} argument differs from the CLI`);
    if (arg && entry.argument && arg.required !== entry.argument.required) {
      gaps.push(`${name} argument required-ness differs from the CLI`);
    }
  }
  for (const entry of CATALOG) {
    if (!program.commands.some((c) => c.name() === entry.id)) gaps.push(`catalog command ${entry.id} is not in the CLI`);
  }
  for (const e of EXCLUDED) {
    const cmd = program.commands.find((c) => c.name() === e.command);
    if (!cmd) gaps.push(`excluded command ${e.command} is not in the CLI`);
    else if (e.flag && !cmd.options.some((o) => o.long === e.flag)) gaps.push(`excluded ${e.command} ${e.flag} is not in the CLI`);
  }
  return gaps;
}

describe('the command catalog', () => {
  it('covers every command and option of the real commander program', () => {
    expect(catalogGaps(buildProgram())).toEqual([]);
  });

  it('fails the walk when the CLI grows a command or option the catalog lacks', () => {
    const program = buildProgram();
    program.command('shiny').description('new').action(() => undefined);
    program.commands.find((c) => c.name() === 'validate')!.option('--strict', 'be strict');
    expect(catalogGaps(program).sort()).toEqual(['command shiny has no catalog entry', 'validate --strict has no catalog entry']);
  });

  it('accounts for every deliberate panel exclusion with a reason', () => {
    expect(EXCLUDED.map((e) => `${e.command}${e.flag ? ` ${e.flag}` : ''}`).sort()).toEqual(
      ['auto --jsonl', 'auto --max-goals', 'auto --queue', 'panel', 'queue', 'run --jsonl', 'status --interval', 'status --watch'].sort(),
    );
    for (const e of EXCLUDED) expect(e.reason.length).toBeGreaterThan(10);
  });

  it('lists the commands the spec names, and marks the mutating ones', () => {
    expect(CATALOG.map((c) => c.id).sort()).toEqual(
      ['auto', 'contract', 'doctor', 'followup', 'init', 'plan', 'run', 'spec', 'status', 'stop', 'validate'].sort(),
    );
    expect(CATALOG.filter((c) => c.mutating).map((c) => c.id).sort()).toEqual(
      ['auto', 'followup', 'init', 'plan', 'run', 'spec'].sort(),
    );
    const run = findCommand('run')!;
    expect(run.options.map((o) => o.flag)).toEqual(
      expect.arrayContaining(['--dry-run', '--run-id', '--new', '--force', '--verbose', '--no-artifacts']),
    );
  });
});

describe('buildArgv', () => {
  const rejects = (command: string, values: unknown, code: ArgvError['code']): void => {
    let caught: unknown;
    try {
      buildArgv(command, values);
    } catch (err) {
      caught = err;
    }
    expect(caught).toBeInstanceOf(ArgvError);
    expect((caught as ArgvError).code).toBe(code);
  };

  it('rejects unknown and excluded commands', () => {
    rejects('rm', {}, 'unknown_command');
    rejects('panel', {}, 'unknown_command');
  });

  it('rejects an unknown option, including an excluded one', () => {
    rejects('validate', { yolo: true }, 'unknown_option');
    rejects('run', { jsonl: true }, 'unknown_option');
    rejects('auto', { jsonl: true }, 'unknown_option');
    rejects('status', { watch: true }, 'unknown_option');
  });

  it('rejects values of the wrong type', () => {
    rejects('run', { dryRun: 'yes' }, 'invalid_value');
    rejects('validate', { plan: 42 }, 'invalid_value');
    rejects('spec', { goal: 'g', questions: '3' }, 'invalid_value');
    rejects('spec', { goal: 'g', questions: 2.5 }, 'invalid_value');
    rejects('spec', { goal: 7 }, 'invalid_value');
    rejects('validate', ['--plan', 'x'], 'invalid_value');
  });

  it('rejects numbers out of range', () => {
    rejects('spec', { goal: 'g', questions: 0 }, 'invalid_value');
    rejects('plan', { questions: 1000 }, 'invalid_value');
  });

  it('accepts fractional autopilot cost and enforces the CLI resume conflicts', () => {
    expect(buildArgv('auto', { maxRounds: 0, fixSeverity: 'minor', maxCost: 1.25 })).toEqual([
      'auto', '--max-rounds', '0', '--fix-severity', 'minor', '--max-cost', '1.25',
    ]);
    for (const maxCost of [-1, Infinity, NaN, '1.25']) rejects('auto', { maxCost }, 'invalid_value');
    for (const maxRounds of [-1, 0.5, Number.MAX_SAFE_INTEGER + 1]) rejects('auto', { maxRounds }, 'invalid_value');
    for (const options of [{ plan: 'plan.json' }, { maxRounds: 0 }, { fixSeverity: 'minor' }, { maxCost: 0 }]) {
      rejects('auto', { resume: true, ...options }, 'invalid_value');
    }
  });

  it("rejects a string value starting with '-', so a value can never become a flag", () => {
    rejects('validate', { plan: '--force' }, 'invalid_value');
    rejects('run', { runId: '-x' }, 'invalid_value');
  });

  it('requires the spec goal, and passes any goal as one element after --', () => {
    rejects('spec', {}, 'invalid_value');
    expect(buildArgv('spec', { goal: '--force; rm -rf / && echo "hi"', noInterview: true })).toEqual([
      'spec',
      '--no-interview',
      '--',
      '--force; rm -rf / && echo "hi"',
    ]);
    expect(buildArgv('plan', {})).toEqual(['plan']);
  });

  it('builds flags from typed values and leaves out what was not given', () => {
    expect(buildArgv('contract')).toEqual(['contract']);
    expect(
      buildArgv('run', { dryRun: true, force: false, plan: 'p.json', runId: '', config: null, noArtifacts: true }),
    ).toEqual(['run', '--plan', 'p.json', '--dry-run', '--no-artifacts']);
    expect(buildArgv('plan', { questions: 3, goal: 'make it' })).toEqual(['plan', '--questions', '3', '--', 'make it']);
  });

  it('knows which invocations are dangerous', () => {
    expect(isDangerous('run', {})).toBe(true);
    expect(isDangerous('run', { dryRun: true })).toBe(false);
    expect(isDangerous('run', { dryRun: true, force: true })).toBe(true);
    expect(isDangerous('run', { dryRun: true, new: true })).toBe(true);
    expect(isDangerous('stop', {})).toBe(true);
    expect(isDangerous('auto', {})).toBe(true);
    expect(isDangerous('auto', { resume: true })).toBe(true);
    expect(isDangerous('init', { force: true })).toBe(true);
    expect(isDangerous('followup', { force: true })).toBe(true);
    expect(isDangerous('init', {})).toBe(false);
    expect(isDangerous('contract', {})).toBe(false);
  });
});

describe('buildArgv against the real commander program (parse only)', () => {
  /** A program whose actions record what they were called with, and which never exits the process. */
  function parseOnly(): { program: Command; calls: Array<{ name: string; args: unknown[]; opts: Record<string, unknown> }> } {
    const program = buildProgram();
    const calls: Array<{ name: string; args: unknown[]; opts: Record<string, unknown> }> = [];
    const silent = { writeOut: () => undefined, writeErr: () => undefined };
    program.exitOverride().configureOutput(silent);
    for (const cmd of program.commands) {
      cmd.exitOverride().configureOutput(silent);
      cmd.action(function (this: Command) {
        calls.push({ name: this.name(), args: [...this.args], opts: this.opts() });
      });
    }
    return { program, calls };
  }

  /** Values setting every option of a command, so every flag is exercised. */
  function everything(command: CatalogCommand): Record<string, unknown> {
    const values: Record<string, unknown> = {};
    for (const o of command.options) {
      if (o.kind === 'boolean') values[o.id] = true;
      else if (o.kind === 'number') values[o.id] = o.min ?? 1;
      else if (o.kind === 'enum') values[o.id] = o.choices?.[0];
      else values[o.id] = `${o.id}-value`;
    }
    if (command.argument) values['goal'] = '-a goal -- with --flags in it';
    return values;
  }

  for (const command of CATALOG) {
    it(`${command.id}: accepted with every compatible option, and with none`, async () => {
      const all = everything(command);
      const cases = [all, command.argument?.required ? { goal: 'g' } : {}];
      for (const option of command.options) {
        if (!option.conflicts?.length) continue;
        const compatible = { ...all };
        for (const id of option.conflicts) delete compatible[id];
        cases.push(compatible);
        delete all[option.id];
      }
      for (const values of cases) {
        const { program, calls } = parseOnly();
        await program.parseAsync(buildArgv(command.id, values), { from: 'user' });
        expect(calls).toHaveLength(1);
        const call = calls[0]!;
        expect(call.name).toBe(command.id);
        if (typeof values['goal'] === 'string') expect(call.args).toEqual([values['goal']]);
        else expect(call.args).toEqual([]);
        for (const o of command.options) {
          const given = values[o.id];
          if (given === undefined) continue;
          const key = o.flag
            .replace(/^--(no-)?/, '')
            .replace(/-([a-z])/g, (_, c: string) => c.toUpperCase());
          const expected = o.flag.startsWith('--no-') ? false : o.kind === 'boolean' ? true
            : command.id === 'auto' && o.kind === 'number' ? given : String(given);
          expect(call.opts[key], `${command.id} ${o.flag}`).toBe(expected);
        }
      }
    });
  }
});
