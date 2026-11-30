import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { writeStarterFiles } from '../src/config/init.js';
import { loadConfig } from '../src/config/load.js';
import { ConfigSchema } from '../src/config/schema.js';
import { exampleConfig, EXAMPLE_CONFIG } from '../src/config/templates.js';
import { runDoctor, sameVendorWarning, type Check, type ProbeResult } from '../src/doctor/doctor.js';

let cwd: string;
beforeEach(() => {
  cwd = mkdtempSync(join(tmpdir(), 'kalfa-reviewer-'));
});
afterEach(() => {
  rmSync(cwd, { recursive: true, force: true });
});

/**
 * Codex is optional. Without it on PATH, `kalfa init` must not write a config
 * whose every review would fail — it writes a claude reviewer instead, on a
 * stronger model than the builder, read-only, and says a different vendor
 * would still be better.
 */
describe('kalfa init picks the reviewer by what is installed', () => {
  it('writes a codex reviewer when codex is available', () => {
    writeStarterFiles(cwd, false, true);
    const { config } = loadConfig(cwd);
    expect(config.agents.reviewer?.provider).toBe('codex');
    expect(readFileSync(resolve(cwd, 'kalfa.yaml'), 'utf8')).toBe(EXAMPLE_CONFIG);
  });

  it('writes a stronger, read-only claude reviewer when it is not', () => {
    writeStarterFiles(cwd, false, false);
    const text = readFileSync(resolve(cwd, 'kalfa.yaml'), 'utf8');
    const { config } = loadConfig(cwd);
    const reviewer = config.agents.reviewer!;

    expect(reviewer.provider).toBe('claude');
    expect(config.agents.builder.model).toBe('sonnet');
    expect(reviewer.model).toBe('opus');
    expect(reviewer.permission_mode).toBe('dontAsk');
    expect(reviewer.disallowed_tools).toEqual(['Edit', 'Write', 'MultiEdit', 'NotebookEdit']);
    expect(reviewer.allowed_tools).toContain('Bash(git diff:*)');
    expect(reviewer.tools).toEqual(['Read', 'Grep', 'Glob', 'Bash']);
    expect(reviewer.strict_mcp_config).toBe(true);
    expect(text).toMatch(/DIFFERENT\s+# vendor is better still/);
  });

  // Both templates go through the real loader: a YAML typo in a template is
  // a broken first run for everyone who uses it.
  it('produces templates the loader accepts, with the new policy fields', () => {
    for (const codexAvailable of [true, false]) {
      writeFileSync(resolve(cwd, 'kalfa.yaml'), exampleConfig({ codexAvailable }), 'utf8');
      const { config } = loadConfig(cwd);
      expect(config.policy.deny_commands).toContain('Bash(git push:*)');
      expect(config.pricing).toEqual({});
    }
  });
});

describe('config: pricing and ceilings', () => {
  it('accepts a pricing table and a task ceiling', () => {
    const config = ConfigSchema.parse({
      agents: { builder: { provider: 'claude' } },
      policy: { review: false, max_task_cost_usd: 2, max_run_cost_usd: 10 },
      pricing: { 'gpt-5': { input_per_mtok: 1, output_per_mtok: 4 } },
    });
    expect(config.policy.max_task_cost_usd).toBe(2);
    expect(config.pricing['gpt-5']?.output_per_mtok).toBe(4);
  });

  it('rejects a price row with a typo rather than ignoring it', () => {
    expect(() =>
      ConfigSchema.parse({
        agents: { builder: { provider: 'claude' } },
        policy: { review: false },
        pricing: { codex: { input_per_mtok: 1, ouptut_per_mtok: 4 } },
      }),
    ).toThrow();
  });
});

describe('the same-vendor warning', () => {
  const config = (builderModel?: string, reviewerModel?: string) =>
    ConfigSchema.parse({
      agents: {
        builder: { provider: 'claude', ...(builderModel ? { model: builderModel } : {}) },
        reviewer: { provider: 'claude', ...(reviewerModel ? { model: reviewerModel } : {}) },
      },
    });

  it('says a different model helps, and a different vendor is better', () => {
    const warning = sameVendorWarning(config('sonnet', 'opus'))!;
    expect(warning.detail).toMatch(/same vendor/);
    expect(warning.lines.join(' ')).toMatch(/Different models \(sonnet builds, opus reviews\) help/);
    expect(warning.lines.join(' ')).toMatch(/different vendor is still better/);
  });

  it('calls the identical model the weakest case', () => {
    expect(sameVendorWarning(config('sonnet', 'sonnet'))!.lines.join(' ')).toMatch(/weakest case/);
    expect(sameVendorWarning(config())!.lines.join(' ')).toMatch(/weakest case/);
  });

  it('is silent across vendors', () => {
    expect(
      sameVendorWarning(
        ConfigSchema.parse({ agents: { builder: { provider: 'claude' }, reviewer: { provider: 'codex' } } }),
      ),
    ).toBeUndefined();
  });
});

describe('doctor: codex is only required when something uses it', () => {
  const probe = async (binary: string): Promise<ProbeResult> =>
    binary === 'codex' ? { found: false } : { found: true, version: '2.1.0 (Claude Code)' };
  const codexCheck = (checks: Check[]): Check => checks.find((c) => c.id === 'cli-codex')!;

  it('skips a missing codex when no agent is configured to use it', async () => {
    writeStarterFiles(cwd, false, false);
    const report = await runDoctor({ cwd, probe });
    const check = codexCheck(report.checks);
    expect(check.status).toBe('skip');
    expect(check.detail).toMatch(/not configured/);
  });

  it('fails a missing codex when the reviewer uses it', async () => {
    writeStarterFiles(cwd, false, true);
    const report = await runDoctor({ cwd, probe });
    expect(codexCheck(report.checks).status).toBe('fail');
  });

  it('warns about a claude reviewer that can still edit', async () => {
    writeFileSync(
      resolve(cwd, 'kalfa.yaml'),
      'agents:\n  builder: { provider: claude }\n  reviewer: { provider: claude, allowed_tools: [Read] }\n',
      'utf8',
    );
    const report = await runDoctor({ cwd, probe });
    expect(report.checks.some((c) => c.id === 'config-agents:reviewer-can-edit')).toBe(true);
  });
});
