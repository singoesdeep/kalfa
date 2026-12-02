import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { parse as parseYaml } from 'yaml';
import { AGENT_SKILL, EXAMPLE_CONFIG } from '../src/config/templates.js';
import { ConfigSchema } from '../src/config/schema.js';
import { LEDGER_FILE, REOPEN_LINE_WINDOW } from '../src/followup/ledger.js';
import { CHALLENGES_TITLE, DEFAULT_MAX_FOLLOWUP_ROUNDS, PLAN_FILE } from '../src/followup/followup.js';
import { DEFAULT_GRACE_MS } from '../src/runner/stop.js';

/**
 * SPEC "Docs": the README and the operator skill must describe `kalfa stop`,
 * status liveness, `kalfa followup` and its ledger, `max_followup_rounds` and
 * `max_chain_cost_usd`, accurately to the code. These checks tie the wording
 * to the constants and schema it describes, so a change to either side that
 * leaves the docs behind fails here.
 */

const README = readFileSync(fileURLToPath(new URL('../README.md', import.meta.url)), 'utf8');
const MAIN = readFileSync(fileURLToPath(new URL('../src/cli/main.ts', import.meta.url)), 'utf8');

describe('the documented commands and settings exist in the code', () => {
  it('registers kalfa stop and kalfa followup with the documented options', () => {
    expect(MAIN).toContain(".command('stop')");
    expect(MAIN).toContain(".command('followup')");
    expect(MAIN).toContain("'--run-id <id>', 'the run to follow up");
  });

  it('accepts both policy keys, with max_followup_rounds defaulting to the documented 3', () => {
    const base = parseYaml(EXAMPLE_CONFIG) as { policy: Record<string, unknown> };
    const parsed = ConfigSchema.parse({ ...base, policy: { ...base.policy, max_chain_cost_usd: 100 } });
    expect(parsed.policy.max_chain_cost_usd).toBe(100);
    expect(parsed.policy.max_followup_rounds).toBe(DEFAULT_MAX_FOLLOWUP_ROUNDS);
    expect(DEFAULT_MAX_FOLLOWUP_ROUNDS).toBe(3);
  });
});

describe.each([
  ['README.md', README],
  ['AGENT_SKILL', AGENT_SKILL],
])('%s', (_name, text) => {
  it('describes kalfa stop: tree kill, journal event, resumable', () => {
    expect(text).toContain('kalfa stop');
    expect(text).toContain('taskkill /PID <pid> /T /F');
    expect(text).toContain(`${DEFAULT_GRACE_MS / 1000} second`);
    expect(text).toContain('run_stopped');
    expect(text).toContain('kalfa run --run-id <id>');
  });

  it('describes status liveness', () => {
    expect(text).toContain('interrupted');
    expect(text).toContain('.kalfa/run.lock');
    expect(text).toMatch(/"live": true\|false/);
  });

  it('describes kalfa followup and the ledger', () => {
    expect(text).toContain('kalfa followup');
    expect(text).toContain(LEDGER_FILE);
    expect(text).toContain(PLAN_FILE);
    expect(text).toContain('<runId>:<task>:<n>');
    expect(text).toContain('docs/review/findings-<runId>.md');
    expect(text).toContain('parentRunId');
    expect(text).toContain(CHALLENGES_TITLE);
    expect(text).toContain(`within ${REOPEN_LINE_WINDOW}`);
  });

  it('describes the round cap and the chain cost cap', () => {
    expect(text).toContain('max_followup_rounds');
    expect(text).toMatch(new RegExp(`max_followup_rounds\`?\\s+\\(default \`?${DEFAULT_MAX_FOLLOWUP_ROUNDS}\`?\\)`));
    expect(text).toContain('residual risk');
    expect(text).toContain('max_chain_cost_usd');
  });
});

describe('README', () => {
  it('lists stop and followup in the command table', () => {
    expect(README).toMatch(/^\| `kalfa stop` \|/m);
    expect(README).toMatch(/^\| `kalfa followup \[--run-id <id>\] \[--force\]` \|/m);
  });

  it('shows both new policy keys in the configuration example', () => {
    expect(README).toMatch(/^ {2}# max_chain_cost_usd: /m);
    expect(README).toMatch(new RegExp(`^ {2}max_followup_rounds: ${DEFAULT_MAX_FOLLOWUP_ROUNDS} `, 'm'));
  });

  it('prints the status chain total line the way status renders it', () => {
    expect(README).toMatch(/chain total \$\d+\.\d{4} over \d+ run\(s\), following up /);
    expect(README).toContain('chainCostUsd');
  });
});
