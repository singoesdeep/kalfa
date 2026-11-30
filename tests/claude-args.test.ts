import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  claudeArgs,
  denySettings,
  describeAbort,
  formatBudget,
  parseClaudeResult,
  parseClaudeStream,
  quoteForCmd,
  runProcess,
} from '../src/agents/provider.js';
import { AgentSchema, ConfigSchema, DEFAULT_DENY_COMMANDS } from '../src/config/schema.js';
import { REVIEW_OUTPUT_SCHEMA } from '../src/prompts/contract.js';
import { parseReviewPayload } from '../src/review/review.js';

/**
 * A claude reviewer answers through `--json-schema`, and the CLI puts that
 * answer in `structured_output` on the result line — as an object, beside a
 * `result` that is the model's last text. (Read from the 2.1.x CLI: `result`
 * only falls back to the stringified object when the text is empty.)
 */
describe('parseClaudeResult: structured output', () => {
  const findings = { findings: [{ severity: 'major', summary: 'off by one', file: 'a.ts', line: 3, suggestion: null, claim: 'other' }] };

  it('prefers structured_output over the prose in result', () => {
    const parsed = parseClaudeResult(
      JSON.stringify({ type: 'result', subtype: 'success', result: 'Here is my review.', structured_output: findings }),
    );
    expect(JSON.parse(parsed.text)).toEqual(findings);
    // And the review parser, which was written for codex, reads it unchanged.
    expect(parseReviewPayload(parsed.text)?.[0]?.summary).toBe('off by one');
  });

  it('keeps result when there is no structured output', () => {
    expect(parseClaudeResult(JSON.stringify({ result: 'plain' })).text).toBe('plain');
    expect(parseClaudeResult(JSON.stringify({ result: 'plain', structured_output: null })).text).toBe('plain');
  });

  it('finds it in a stream-json transcript too', () => {
    const stdout = [
      JSON.stringify({ type: 'system', subtype: 'init' }),
      JSON.stringify({ type: 'result', subtype: 'success', result: '', structured_output: { findings: [] }, total_cost_usd: 0.01 }),
    ].join('\n');
    const parsed = parseClaudeStream(stdout);
    expect(parsed.text).toBe('{"findings":[]}');
    expect(parsed.costUsd).toBe(0.01);
  });

  it('recognises the budget stop and says what set the budget', () => {
    const parsed = parseClaudeResult(
      JSON.stringify({ subtype: 'error_max_budget_usd', is_error: true, total_cost_usd: 0.5 }),
    );
    expect(parsed.aborted).toBe(true);
    expect(parsed.budgetExceeded).toBe(true);
    expect(describeAbort('error_max_budget_usd')).toMatch(/budget/);
    expect(describeAbort('error_max_structured_output_retries')).toMatch(/schema/);
  });
});

describe('claudeArgs', () => {
  const agent = AgentSchema.parse({ provider: 'claude', model: 'sonnet' });

  it('passes the schema inline, minified, and never a path', () => {
    const args = claudeArgs(agent, { jsonSchema: REVIEW_OUTPUT_SCHEMA });
    const value = args[args.indexOf('--json-schema') + 1]!;
    expect(JSON.parse(value)).toEqual(REVIEW_OUTPUT_SCHEMA);
    expect(value).not.toMatch(/\s/);
  });

  it('passes the budget, the settings file and the system prompt file', () => {
    const args = claudeArgs(agent, {
      maxBudgetUsd: 1.23456,
      settingsFile: '/tmp/s.json',
      systemPromptFile: '/tmp/p.md',
    });
    expect(args[args.indexOf('--max-budget-usd') + 1]).toBe('1.2345');
    expect(args[args.indexOf('--settings') + 1]).toBe('/tmp/s.json');
    expect(args[args.indexOf('--append-system-prompt-file') + 1]).toBe('/tmp/p.md');
    expect(args).not.toContain('--append-system-prompt');
  });

  // On Windows cmd.exe ends the command at a line break, dropping every flag
  // behind it. Nothing claude is given on argv may contain one.
  it('puts no line break on the command line', () => {
    const args = claudeArgs(agent, {
      jsonSchema: REVIEW_OUTPUT_SCHEMA,
      maxBudgetUsd: 2,
      settingsFile: 'x',
      systemPromptFile: 'y',
    });
    expect(args.some((a) => /[\r\n]/.test(a))).toBe(false);
  });

  it('omits what it was not given', () => {
    const args = claudeArgs(agent);
    for (const flag of ['--json-schema', '--max-budget-usd', '--settings', '--append-system-prompt-file']) {
      expect(args).not.toContain(flag);
    }
  });

  it('formats a budget down, never up', () => {
    expect(formatBudget(0.99999)).toBe('0.9999');
    expect(formatBudget(0)).toBe('0.0001');
  });
});

describe('a claude reviewer is read-only by default', () => {
  const reviewerOf = (raw: Record<string, unknown>) =>
    ConfigSchema.parse({ agents: { builder: { provider: 'claude' }, reviewer: raw } }).agents.reviewer!;

  it('gets the read-only tools and dontAsk when it names none', () => {
    const reviewer = reviewerOf({ provider: 'claude', model: 'opus' });
    expect(reviewer.permission_mode).toBe('dontAsk');
    expect(reviewer.disallowed_tools).toEqual(['Edit', 'Write', 'MultiEdit', 'NotebookEdit']);
    expect(reviewer.allowed_tools).toContain('Bash(git diff:*)');
    expect(reviewer.allowed_tools).not.toContain('Bash');
    // and they reach the command line
    const args = claudeArgs(reviewer);
    expect(args).not.toContain('--dangerously-skip-permissions');
    expect(args.slice(args.indexOf('--disallowed-tools'))).toContain('Write');
  });

  // Seen on the 2.1.x CLI: without --tools a -p session also carries
  // PowerShell, subagents, schedulers and every installed MCP server. With
  // these two flags it carries Read, Grep, Glob, Bash and StructuredOutput.
  it('is offered only the read-only built-ins, and no MCP servers', () => {
    const reviewer = reviewerOf({ provider: 'claude' });
    expect(reviewer.tools).toEqual(['Read', 'Grep', 'Glob', 'Bash']);
    expect(reviewer.strict_mcp_config).toBe(true);
    const args = claudeArgs(reviewer);
    expect(args[args.indexOf('--tools') + 1]).toBe('Read,Grep,Glob,Bash');
    expect(args).toContain('--strict-mcp-config');
  });

  it('never narrows the builder this way', () => {
    const builder = ConfigSchema.parse({ agents: { builder: { provider: 'claude' } }, policy: { review: false } })
      .agents.builder;
    const args = claudeArgs(builder);
    expect(args).not.toContain('--tools');
    expect(args).not.toContain('--strict-mcp-config');
  });

  it('never overrides a choice the config made', () => {
    const reviewer = reviewerOf({
      provider: 'claude',
      permission_mode: 'acceptEdits',
      disallowed_tools: ['Edit'],
    });
    expect(reviewer.permission_mode).toBe('acceptEdits');
    expect(reviewer.disallowed_tools).toEqual(['Edit']);
    expect(reviewer.allowed_tools).toBeUndefined();
  });

  it('leaves a codex reviewer and the builder alone', () => {
    const config = ConfigSchema.parse({
      agents: { builder: { provider: 'claude' }, reviewer: { provider: 'codex' } },
    });
    expect(config.agents.reviewer?.allowed_tools).toBeUndefined();
    expect(config.agents.builder.permission_mode).toBe('bypassPermissions');
    expect(config.agents.builder.disallowed_tools).toBeUndefined();
  });
});

describe('deny settings', () => {
  it('defaults to the irreversible commands and can be switched off', () => {
    const on = ConfigSchema.parse({ agents: { builder: { provider: 'claude' } }, policy: { review: false } });
    expect(on.policy.deny_commands).toEqual(DEFAULT_DENY_COMMANDS);
    for (const rule of ['Bash(git push:*)', 'Bash(git push)', 'Bash(git reset --hard:*)', 'Bash(rm -rf:*)', 'Bash(npm publish:*)']) {
      expect(on.policy.deny_commands).toContain(rule);
    }
    const off = ConfigSchema.parse({ agents: { builder: { provider: 'claude' } }, policy: { review: false, deny_commands: [] } });
    expect(off.policy.deny_commands).toEqual([]);
  });

  // On Windows claude offers PowerShell beside Bash; a Bash-only list would
  // leave `git push` one tool away.
  it('denies every git and publish command through PowerShell too', () => {
    const bash = DEFAULT_DENY_COMMANDS.filter((r) => r.startsWith('Bash(') && r !== 'Bash(rm -rf:*)');
    for (const rule of bash) {
      expect(DEFAULT_DENY_COMMANDS).toContain(rule.replace(/^Bash\(/, 'PowerShell('));
    }
  });

  it('is a Claude Code settings document with permissions.deny', () => {
    expect(denySettings(['Bash(git push:*)'])).toEqual({ permissions: { deny: ['Bash(git push:*)'] } });
  });
});

describe('quoteForCmd: arguments that contain quotes', () => {
  it('is unchanged for every argument without a quote', () => {
    expect(quoteForCmd('a b')).toBe('"a b"');
    expect(quoteForCmd('Bash(git diff:*)')).toBe('"Bash(git diff:*)"');
  });

  it('escapes embedded quotes the way an argv parser reads them', () => {
    expect(quoteForCmd('{"a":1}')).toBe('"{\\"a\\":1}"');
  });

  it('caret-escapes a metacharacter cmd.exe would see outside its quote state', () => {
    // After `\"` cmd believes it is outside quotes, so the `&` there is live.
    expect(quoteForCmd('x"&"y')).toBe('"x\\"^&\\"y"');
  });
});

/**
 * The real round trip, through cmd.exe, into a program's argv. String
 * equality above proves only that the escaping is what was intended; this
 * proves it is what Windows does. Both shapes are covered: a native binary (as
 * the claude installer ships) and a `.cmd` shim (as npm installs one), which
 * parses the line a second time.
 */
describe.runIf(process.platform === 'win32')('quoteForCmd: round trip through cmd.exe', () => {
  let dir: string;
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'kalfa-argv-'));
    writeFileSync(join(dir, 'argv.cjs'), 'process.stdout.write(JSON.stringify(process.argv.slice(2)))', 'utf8');
    writeFileSync(join(dir, 'shim.cmd'), `@"${process.execPath}" "%~dp0argv.cjs" %*\r\n`, 'utf8');
  });
  afterEach(() => rmSync(dir, { recursive: true, force: true }));

  const sent = [
    '--json-schema',
    JSON.stringify(REVIEW_OUTPUT_SCHEMA),
    '--allowed-tools',
    'Read',
    'Bash(git diff:*)',
    '--settings',
    String.raw`C:\Users\John Smith\settings.json`,
    '--after',
  ];

  it('arrives intact at a native program', async () => {
    const res = await runProcess(process.execPath, [join(dir, 'argv.cjs'), ...sent], '', {
      cwd: dir,
      timeoutMs: 20_000,
    });
    expect(JSON.parse(res.stdout)).toEqual(sent);
  }, 30_000);

  it('arrives intact through a .cmd shim', async () => {
    const res = await runProcess(join(dir, 'shim.cmd'), sent, '', { cwd: dir, timeoutMs: 20_000 });
    expect(JSON.parse(res.stdout)).toEqual(sent);
  }, 30_000);

  it('refuses a multi-line argument instead of silently truncating the line', async () => {
    await expect(
      runProcess(process.execPath, [join(dir, 'argv.cjs'), 'one\ntwo', '--after'], '', {
        cwd: dir,
        timeoutMs: 20_000,
      }),
    ).rejects.toThrow(/multi-line/);
  });
});

