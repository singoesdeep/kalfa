/**
 * The panel's command catalog: every CLI command and option the panel may
 * run, described as data (docs/PANEL.md, P3). The client names a command id
 * and typed values; `buildArgv` turns them into an argv array from this
 * allow-list. Nothing here ever builds a string for a shell.
 *
 * `tests/panel-commands.test.ts` walks the real commander program and fails
 * when a command or option has neither an entry here nor a place in
 * `EXCLUDED`, so the catalog cannot silently fall behind the CLI.
 */

export type OptionKind = 'boolean' | 'string' | 'number' | 'enum';

export interface CatalogOption {
  /** The key in `values`, e.g. `dryRun`. */
  readonly id: string;
  /** The long flag exactly as commander declares it, e.g. `--dry-run`. */
  readonly flag: string;
  readonly kind: OptionKind;
  /** What the CLI does when the option is not given (for display only). */
  readonly default?: string | number | boolean;
  readonly help: string;
  /** Setting it makes the whole invocation dangerous (needs `confirm: true`). */
  readonly dangerous?: boolean;
  /** `number` only: inclusive bounds; integers unless fractions are enabled. */
  readonly min?: number;
  readonly max?: number;
  readonly fractional?: boolean;
  /** Option ids that cannot be supplied together with this option. */
  readonly conflicts?: readonly string[];
  /** `enum` only: the accepted values. */
  readonly choices?: readonly string[];
}

export interface CatalogArgument {
  /** The key in `values`: always `goal`. */
  readonly id: 'goal';
  readonly required: boolean;
  readonly help: string;
}

export interface CatalogCommand {
  readonly id: string;
  /**
   * The command's words in argv when it is a subcommand (`['queue', 'add']`
   * for `queue-add`); absent, the id is the one word.
   */
  readonly path?: readonly string[];
  readonly description: string;
  readonly options: readonly CatalogOption[];
  /** Free text passed as one argv element after `--`. */
  readonly argument?: CatalogArgument;
  /**
   * Dangerous whatever the values (`stop`), or unless the named boolean
   * option is set (`run` unless `dryRun`).
   */
  readonly dangerous?: true | { readonly unless: string };
  /** Changes the repository; only one such job may be active at a time. */
  readonly mutating: boolean;
  /** Reads answers from stdin (the spec/plan interview); stdin is piped. */
  readonly acceptsInput?: boolean;
}

/** A command or option of the CLI the panel deliberately does not offer. */
export interface Exclusion {
  /** The command's words, space-separated for a subcommand (`queue list`). */
  readonly command: string;
  /** Absent: the whole command is excluded. */
  readonly flag?: string;
  readonly reason: string;
}

const CONFIG: CatalogOption = { id: 'config', flag: '--config', kind: 'string', help: 'config file' };
const PLAN_FILE: CatalogOption = {
  id: 'plan',
  flag: '--plan',
  kind: 'string',
  default: 'kalfa.plan.json',
  help: 'plan file',
};
const MODEL: CatalogOption = { id: 'model', flag: '--model', kind: 'string', help: 'model for the planner' };
const QUESTIONS: CatalogOption = {
  id: 'questions',
  flag: '--questions',
  kind: 'number',
  default: 6,
  min: 1,
  max: 20,
  help: 'maximum questions to ask',
};

export const CATALOG: readonly CatalogCommand[] = [
  {
    id: 'doctor',
    description: 'Check that this repository and machine are ready for a run',
    mutating: false,
    options: [
      CONFIG,
      PLAN_FILE,
      { id: 'json', flag: '--json', kind: 'boolean', default: false, help: 'machine-readable output' },
    ],
  },
  {
    id: 'init',
    description: 'Write a starter kalfa.yaml, kalfa.plan.json, and the agent skill',
    mutating: true,
    options: [
      { id: 'force', flag: '--force', kind: 'boolean', default: false, dangerous: true, help: 'overwrite existing files' },
    ],
  },
  {
    id: 'spec',
    description: 'Write docs/PRD.md and docs/SPEC.md by inspecting this repository',
    mutating: true,
    acceptsInput: true,
    argument: { id: 'goal', required: true, help: 'what you want built, in a sentence or two' },
    options: [
      MODEL,
      { id: 'noInterview', flag: '--no-interview', kind: 'boolean', default: false, help: 'skip the questions' },
      QUESTIONS,
      {
        id: 'force',
        flag: '--force',
        kind: 'boolean',
        default: false,
        dangerous: true,
        help: 'overwrite existing documents',
      },
    ],
  },
  {
    id: 'plan',
    description: 'Generate a validated kalfa.plan.json by inspecting this repository',
    mutating: true,
    acceptsInput: true,
    argument: {
      id: 'goal',
      required: false,
      help: 'what the run should accomplish; optional once docs/SPEC.md exists',
    },
    options: [
      { id: 'out', flag: '--out', kind: 'string', default: 'kalfa.plan.json', help: 'where to write the plan' },
      MODEL,
      {
        id: 'noInterview',
        flag: '--no-interview',
        kind: 'boolean',
        default: false,
        help: 'skip the questions and generate straight from the goal',
      },
      QUESTIONS,
      {
        id: 'force',
        flag: '--force',
        kind: 'boolean',
        default: false,
        dangerous: true,
        help: 'overwrite an existing plan file',
      },
      {
        id: 'printPrompt',
        flag: '--print-prompt',
        kind: 'boolean',
        default: false,
        help: 'print the planning prompt and exit — no API call',
      },
    ],
  },
  {
    id: 'validate',
    description: 'Check the config and plan without running anything',
    mutating: false,
    options: [CONFIG, PLAN_FILE],
  },
  {
    id: 'run',
    description: 'Run the plan unattended',
    mutating: true,
    dangerous: { unless: 'dryRun' },
    options: [
      CONFIG,
      PLAN_FILE,
      {
        id: 'runId',
        flag: '--run-id',
        kind: 'string',
        help: 'resume an existing run instead of starting a new one',
      },
      { id: 'dryRun', flag: '--dry-run', kind: 'boolean', default: false, help: 'print the execution order and exit' },
      {
        id: 'force',
        flag: '--force',
        kind: 'boolean',
        default: false,
        dangerous: true,
        help: 'take the run lock even if another run appears to hold it',
      },
      {
        id: 'new',
        flag: '--new',
        kind: 'boolean',
        default: false,
        dangerous: true,
        help: 'start a fresh run even though an earlier one was interrupted',
      },
      {
        id: 'verbose',
        flag: '--verbose',
        kind: 'boolean',
        default: false,
        help: 'print every command, tool call and gate line as it happens',
      },
      {
        id: 'noArtifacts',
        flag: '--no-artifacts',
        kind: 'boolean',
        default: false,
        help: 'do not persist per-attempt stdout, gate output or reviews',
      },
    ],
  },
  {
    id: 'auto',
    description: 'Run the plan and follow up on review findings until the chain stops',
    mutating: true,
    dangerous: true,
    options: [
      CONFIG,
      { ...PLAN_FILE, help: 'initial plan file (default: kalfa.plan.json)' },
      {
        id: 'resume', flag: '--resume', kind: 'boolean', default: false,
        conflicts: ['plan', 'maxRounds', 'fixSeverity', 'maxCost', 'maxGoals'],
        help: 'continue the most recent unfinished chain using its saved plan and limits',
      },
      {
        id: 'maxRounds', flag: '--max-rounds', kind: 'number', min: 0, max: Number.MAX_SAFE_INTEGER,
        help: 'maximum follow-up rounds after the initial run',
      },
      {
        id: 'fixSeverity', flag: '--fix-severity', kind: 'enum', choices: ['blocker', 'major', 'minor'],
        help: 'lowest finding severity to follow up',
      },
      {
        id: 'maxCost', flag: '--max-cost', kind: 'number', min: 0, fractional: true,
        help: 'whole-chain cost ceiling in USD',
      },
      {
        id: 'queue', flag: '--queue', kind: 'boolean', default: false,
        conflicts: ['plan'],
        help: 'plan and run each pending goal of kalfa.queue.json, each stacked on the last; --max-cost then caps the whole queue',
      },
      {
        id: 'maxGoals', flag: '--max-goals', kind: 'number', min: 1, max: Number.MAX_SAFE_INTEGER,
        help: 'with --queue: stop after starting this many goals',
      },
      {
        id: 'verbose', flag: '--verbose', kind: 'boolean', default: false,
        help: 'print every command, tool call and gate line as it happens',
      },
    ],
  },
  {
    id: 'queue-add',
    path: ['queue', 'add'],
    description: 'Append a pending goal to kalfa.queue.json and print its id',
    mutating: true,
    dangerous: true,
    argument: { id: 'goal', required: true, help: 'the sentence the planner gets' },
    options: [
      { id: 'spec', flag: '--spec', kind: 'string', help: 'repository path to a document the planner must follow' },
    ],
  },
  {
    id: 'status',
    description: 'Where the current run got to',
    mutating: false,
    options: [
      PLAN_FILE,
      { id: 'json', flag: '--json', kind: 'boolean', default: false, help: 'machine-readable output' },
    ],
  },
  {
    id: 'followup',
    description:
      "Carry a run's review findings forward: the kalfa.findings.json ledger, a findings list and a follow-up plan",
    mutating: true,
    options: [
      { id: 'runId', flag: '--run-id', kind: 'string', help: 'the run to follow up (default: the most recent one)' },
      {
        id: 'force',
        flag: '--force',
        kind: 'boolean',
        default: false,
        dangerous: true,
        help: 'overwrite an existing kalfa.plan.json',
      },
    ],
  },
  {
    id: 'stop',
    description: 'End the running kalfa process and its descendants; the run stays resumable',
    mutating: false,
    dangerous: true,
    options: [],
  },
  {
    id: 'contract',
    description: 'Print the autonomy contract handed to every agent',
    mutating: false,
    options: [],
  },
];

/** What the panel leaves out of the CLI, and why. The catalog test reads this. */
export const EXCLUDED: readonly Exclusion[] = [
  {
    command: 'status',
    flag: '--watch',
    reason: 'the panel has its own live view; a watching job would never end on its own',
  },
  {
    command: 'status',
    flag: '--interval',
    reason: 'only meaningful with --watch, which the panel does not offer',
  },
  {
    command: 'run',
    flag: '--jsonl',
    reason: 'the panel has its own live view built on the journal; prose output is what the console shows',
  },
  {
    command: 'auto',
    flag: '--jsonl',
    reason: 'the panel has its own live view built on the journal; prose output is what the console shows',
  },
  {
    command: 'panel',
    reason: 'the panel is already running; starting another from inside it serves nothing',
  },
  // `queue add` is catalogued as `queue-add`; the rest of the group edits or
  // lists the file one goal at a time, which the Queue view does not offer.
  {
    command: 'queue list',
    reason: 'the Queue view shows kalfa.queue.json and the queue state; a text listing adds nothing',
  },
  {
    command: 'queue remove',
    reason: 'the panel only appends goals; editing the queue file stays with the CLI',
  },
  {
    command: 'queue skip',
    reason: 'the panel only appends goals; editing the queue file stays with the CLI',
  },
  {
    command: 'gc',
    reason: 'removing worktrees and artifacts is a deliberate cleanup that stays with the CLI',
  },
];

export class ArgvError extends Error {
  constructor(
    readonly code: 'unknown_command' | 'unknown_option' | 'invalid_value',
    message: string,
  ) {
    super(message);
    this.name = 'ArgvError';
  }
}

export function findCommand(commandId: string): CatalogCommand | undefined {
  return CATALOG.find((c) => c.id === commandId);
}

const isPlainObject = (v: unknown): v is Record<string, unknown> =>
  typeof v === 'object' && v !== null && !Array.isArray(v);

/** `undefined`, `null` and `''` all mean "not given". */
const absent = (v: unknown): boolean => v === undefined || v === null || v === '';

function checkString(what: string, value: unknown): string {
  if (typeof value !== 'string') throw new ArgvError('invalid_value', `${what} must be a string`);
  if (value.startsWith('-')) {
    throw new ArgvError('invalid_value', `${what} must not start with '-' (it would be read as a flag)`);
  }
  if (value.includes('\0')) throw new ArgvError('invalid_value', `${what} must not contain a NUL character`);
  return value;
}

/**
 * Turn a command id and typed values into the argv that follows the CLI
 * entry: `[...words, ...flags, '--', goal]`, where the words are the
 * entry's `path`, or its id. Throws `ArgvError` for an
 * unknown command or option, a value of the wrong type, a number out of
 * range, or a string value starting with `-`.
 */
export function buildArgv(commandId: string, values: unknown = {}): string[] {
  const command = findCommand(commandId);
  if (!command) throw new ArgvError('unknown_command', `unknown command: ${String(commandId)}`);
  if (absent(values)) values = {};
  if (!isPlainObject(values)) throw new ArgvError('invalid_value', 'values must be an object');

  const argv = [...(command.path ?? [command.id])];
  for (const key of Object.keys(values)) {
    if (key === command.argument?.id) continue;
    if (!command.options.some((o) => o.id === key)) {
      throw new ArgvError('unknown_option', `${command.id} has no option ${key}`);
    }
  }

  for (const option of command.options) {
    const value = values[option.id];
    if (absent(value)) continue;
    const what = `${command.id} ${option.flag}`;
    if (value !== false) {
      for (const id of option.conflicts ?? []) {
        if (!absent(values[id]) && values[id] !== false) {
          const other = command.options.find((candidate) => candidate.id === id);
          throw new ArgvError('invalid_value', `${what} cannot be used with ${other?.flag ?? id}`);
        }
      }
    }
    switch (option.kind) {
      case 'boolean':
        if (typeof value !== 'boolean') throw new ArgvError('invalid_value', `${what} must be true or false`);
        if (value) argv.push(option.flag);
        break;
      case 'string':
        argv.push(option.flag, checkString(what, value));
        break;
      case 'number': {
        if (typeof value !== 'number' || !(option.fractional ? Number.isFinite(value) : Number.isInteger(value))) {
          throw new ArgvError('invalid_value', `${what} must be ${option.fractional ? 'a finite number' : 'a whole number'}`);
        }
        if ((option.min !== undefined && value < option.min) || (option.max !== undefined && value > option.max)) {
          throw new ArgvError(
            'invalid_value',
            `${what} must be between ${option.min ?? '-∞'} and ${option.max ?? '∞'}`,
          );
        }
        argv.push(option.flag, String(value));
        break;
      }
      case 'enum':
        if (typeof value !== 'string' || !(option.choices ?? []).includes(value)) {
          throw new ArgvError('invalid_value', `${what} must be one of: ${(option.choices ?? []).join(', ')}`);
        }
        argv.push(option.flag, value);
        break;
    }
  }

  if (command.argument) {
    const goal = values[command.argument.id];
    if (absent(goal)) {
      if (command.argument.required) {
        throw new ArgvError('invalid_value', `${command.id} needs a ${command.argument.id}`);
      }
    } else {
      if (typeof goal !== 'string') {
        throw new ArgvError('invalid_value', `${command.id} ${command.argument.id} must be a string`);
      }
      if (goal.includes('\0')) {
        throw new ArgvError('invalid_value', `${command.id} ${command.argument.id} must not contain a NUL character`);
      }
      // After `--`, commander reads it as an argument even if it starts with `-`.
      argv.push('--', goal);
    }
  }
  return argv;
}

/**
 * Whether running this needs `confirm: true`: `auto`, `queue-add`, `stop`, `run` without
 * `--dry-run`, and anything with a dangerous option (`--force`, `--new`) set.
 * Call it on values `buildArgv` has accepted.
 */
export function isDangerous(commandId: string, values: unknown = {}): boolean {
  const command = findCommand(commandId);
  if (!command) return false;
  const v = isPlainObject(values) ? values : {};
  if (command.dangerous === true) return true;
  if (command.dangerous && v[command.dangerous.unless] !== true) return true;
  return command.options.some((o) => o.dangerous && v[o.id] === true);
}
