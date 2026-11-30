import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  AgentInvoker,
  CodexUsage,
  codexArgs,
  codexMessageFromJsonl,
  codexOutcome,
  estimateCostUsd,
  priceFor,
} from '../src/agents/provider.js';
import { AgentSchema, DEFAULT_PRICING } from '../src/config/schema.js';

const turn = (input: number, cached: number, output: number): string =>
  JSON.stringify({
    type: 'turn.completed',
    usage: { input_tokens: input, cached_input_tokens: cached, output_tokens: output, reasoning_output_tokens: 7 },
  });

/**
 * codex reports tokens, not dollars, and its event format has moved between
 * releases. A parse failure must cost the estimate, never the review.
 */
describe('CodexUsage', () => {
  it('sums turn.completed usage across turns', () => {
    const usage = new CodexUsage();
    usage.add(JSON.stringify({ type: 'thread.started', thread_id: 't' }));
    usage.add(turn(1000, 200, 50));
    usage.add(turn(500, 100, 25));
    expect(usage.seen).toBe(true);
    // reasoning_output_tokens is a breakdown of output_tokens, not an extra
    expect(usage.total()).toEqual({ input: 1500, cachedInput: 300, output: 75 });
  });

  it('reads the older cumulative token_count shape', () => {
    const usage = new CodexUsage();
    usage.add(JSON.stringify({ msg: { type: 'token_count', info: { total_token_usage: { input_tokens: 10, output_tokens: 2 } } } }));
    usage.add(JSON.stringify({ msg: { type: 'token_count', info: { total_token_usage: { input_tokens: 30, output_tokens: 4 } } } }));
    expect(usage.total()).toEqual({ input: 30, cachedInput: 0, output: 4 });
  });

  it('ignores noise without losing what it has', () => {
    const usage = new CodexUsage();
    for (const line of ['not json', '42', 'null', '{"type":"turn.completed"}', '{"type":"item.completed","item":{}}']) {
      usage.add(line);
    }
    expect(usage.seen).toBe(false);
    usage.add(turn(1, 0, 1));
    usage.add('garbage');
    expect(usage.total()).toEqual({ input: 1, cachedInput: 0, output: 1 });
  });
});

describe('estimating cost', () => {
  const price = { input_per_mtok: 2, cached_input_per_mtok: 0.5, output_per_mtok: 8 };

  it('prices cached input at its own rate and the rest at the input rate', () => {
    // 1M input of which 400k cached, 100k output: 0.6*2 + 0.4*0.5 + 0.1*8
    expect(estimateCostUsd({ input: 1_000_000, cachedInput: 400_000, output: 100_000 }, price)).toBeCloseTo(2.2, 10);
  });

  it('falls back to the input rate when no cached rate is given', () => {
    expect(
      estimateCostUsd({ input: 1_000_000, cachedInput: 1_000_000, output: 0 }, { input_per_mtok: 2, output_per_mtok: 8 }),
    ).toBeCloseTo(2, 10);
  });

  it('looks the price up by model, then by provider when no model is set', () => {
    const user = { 'my-model': price };
    expect(priceFor({ provider: 'codex', model: 'my-model' }, user)).toEqual(price);
    expect(priceFor({ provider: 'codex' }, {})).toEqual(DEFAULT_PRICING['codex']);
    expect(priceFor({ provider: 'codex' }, { codex: price })).toEqual(price);
  });

  // Pricing a model nobody listed at the default model's rate would be a
  // confident wrong number. Unknown is the honest answer.
  it('has no price for an unlisted model rather than borrowing one', () => {
    expect(priceFor({ provider: 'codex', model: 'something-new' }, {})).toBeUndefined();
  });
});

describe('codex exec --json', () => {
  it('asks for JSONL events', () => {
    expect(codexArgs(AgentSchema.parse({ provider: 'codex' }))).toContain('--json');
  });

  it('can recover the final message from the event log when no answer file exists', () => {
    const log = [
      JSON.stringify({ type: 'item.completed', item: { id: '1', type: 'agent_message', text: 'first' } }),
      JSON.stringify({ type: 'item.completed', item: { id: '2', type: 'command_execution', command: 'ls' } }),
      JSON.stringify({ type: 'item.completed', item: { id: '3', type: 'agent_message', text: '{"findings":[]}' } }),
      turn(1, 0, 1),
    ].join('\n');
    expect(codexMessageFromJsonl(log)).toBe('{"findings":[]}');
    expect(codexMessageFromJsonl('plain text')).toBeUndefined();
  });
});

describe('codexOutcome: killed for cost', () => {
  const base = { stdout: '', code: null, timedOut: false, timeoutMs: 1000, stderr: '' };
  const budgetKill = { estimateUsd: 2.5, budgetUsd: 1 };

  it('is its own outcome, not a timeout', () => {
    const out = codexOutcome({ ...base, budgetKill });
    expect(out.ok).toBe(false);
    expect(out.budgetExceeded).toBe(true);
    expect(out.error).toMatch(/estimated cost/);
    expect(out.error).not.toMatch(/timed out/);
  });

  // Usage arrives with the completed turn, so the answer is often already on
  // disk and already paid for. Discarding it would save nothing.
  it('keeps an answer that was already written, and says so', () => {
    const out = codexOutcome({ ...base, budgetKill, answerFile: '{"findings":[]}' });
    expect(out.ok).toBe(true);
    expect(out.budgetExceeded).toBe(true);
    expect(out.note).toMatch(/answer used/);
  });
});

/**
 * The kill itself, end to end: a stand-in `codex` on PATH reports a turn that
 * is far over budget and then hangs. Kalfa must kill it on the estimate, well
 * before the timeout, and still report what it cost.
 */
describe('AgentInvoker: a codex run over its budget is killed', () => {
  let dir: string;
  const originalPath = process.env.PATH;

  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'kalfa-fake-codex-'));
    const script = join(dir, 'fake-codex.cjs');
    writeFileSync(
      script,
      `process.stdout.write(${JSON.stringify(turn(1_000_000, 0, 1_000_000))} + '\\n');
       setTimeout(() => {}, 60000);`,
      'utf8',
    );
    if (process.platform === 'win32') {
      writeFileSync(join(dir, 'codex.cmd'), `@"${process.execPath}" "${script}" %*\r\n`, 'utf8');
    } else {
      const bin = join(dir, 'codex');
      writeFileSync(bin, `#!/bin/sh\nexec "${process.execPath}" "${script}" "$@"\n`, 'utf8');
      chmodSync(bin, 0o755);
    }
    process.env.PATH = dir + delimiter + (originalPath ?? '');
  });

  afterEach(() => {
    process.env.PATH = originalPath;
    try {
      rmSync(dir, { recursive: true, force: true });
    } catch {
      // A killed child may hold the directory briefly on Windows.
    }
  });

  it('kills on the estimate and reports the estimated cost', async () => {
    const agent = AgentSchema.parse({ provider: 'codex', timeout_ms: 45_000 });
    const started = Date.now();
    const run = await new AgentInvoker(agent).invoke('review this', { cwd: dir, maxBudgetUsd: 1 });

    expect(Date.now() - started).toBeLessThan(20_000);
    expect(run.ok).toBe(false);
    expect(run.budgetExceeded).toBe(true);
    expect(run.costQuality).toBe('estimated');
    // 1M input at 1.25 + 1M output at 10, from the built-in codex estimate
    expect(run.costUsd).toBeCloseTo(11.25, 6);
    expect(run.error).toMatch(/estimated cost/);
  }, 40_000);

  it('is never killed for cost without a ceiling, and still reports an estimate', async () => {
    // Same fake, but no ceiling: it hangs, so the timeout ends it — what
    // matters here is that the cost is an estimate, not unknown.
    const agent = AgentSchema.parse({ provider: 'codex', timeout_ms: 1500 });
    const run = await new AgentInvoker(agent).invoke('review this', { cwd: dir });
    expect(run.budgetExceeded).toBeUndefined();
    expect(run.costQuality).toBe('estimated');
    expect(run.costUsd).toBeCloseTo(11.25, 6);
  }, 40_000);
});
