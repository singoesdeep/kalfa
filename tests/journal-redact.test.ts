import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { Journal, type JournalEvent } from '../src/journal/journal.js';
import { Redactor } from '../src/state/redact.js';

let cwd: string;

beforeEach(() => {
  cwd = mkdtempSync(join(tmpdir(), 'kalfa-journal-redact-'));
});

afterEach(() => {
  rmSync(cwd, { recursive: true, force: true });
});

/** A journal with only the given patterns, as `kalfa auto --jsonl` builds it. */
function journalWith(runId: string, patterns: string[]) {
  const streamed: JournalEvent[] = [];
  const journal = new Journal(cwd, runId, '.kalfa', new Redactor(patterns, {}), (event) => streamed.push(event));
  const disk = () => readFileSync(journal.path, 'utf8');
  return { journal, streamed, disk };
}

describe('F1.6: redaction keeps what the whole-line pass covered', () => {
  it('keeps a run id masked when a field-aware pattern forces the envelope fallback', () => {
    const { journal, streamed, disk } = journalWith('secret-run-7', ['"runId":"[^"]+"']);
    journal.event('auto_start', { chainId: 'c1' });
    const text = disk();
    expect(text).not.toContain('secret-run-7');
    expect(JSON.stringify(streamed)).not.toContain('secret-run-7');
    const [line] = text.trim().split('\n');
    expect(JSON.parse(line!)).toEqual(streamed[0]);
    expect(streamed[0]).toMatchObject({ type: 'auto_start', runId: '[redacted]' });
  });

  it('keeps a field covered by a cross-field match masked when a finer rule changes its neighbour', () => {
    const { journal, streamed, disk } = journalWith('r1', [
      '"costUsd":0\\.01,"finalBranch":"[^"]*"',
      '"costUsd":0\\.01',
    ]);
    journal.event('auto_end', { chainId: 'c1', reason: 'converged', costUsd: 0.01, finalBranch: 'kalfa/private-branch' });
    const text = disk();
    expect(text).not.toContain('private-branch');
    expect(JSON.stringify(streamed)).not.toContain('private-branch');
    const [line] = text.trim().split('\n');
    expect(JSON.parse(line!)).toEqual(streamed[0]);
    expect(streamed[0]).toMatchObject({
      type: 'auto_end', reason: 'converged', costUsd: '[redacted]', finalBranch: '[redacted]',
    });
  });
});

describe('F2.6: the fallback keeps what the whole-line pass did to keys', () => {
  it('keeps a key redacted when its rule matches only in the context of the original value', () => {
    const { journal, streamed, disk } = journalWith('r1', ['privateKey(?=":123)', '"chainId":"c1"']);
    journal.event('auto_start', { chainId: 'c1', settings: { privateKey: 123 } });
    const text = disk();
    expect(text).not.toContain('privateKey');
    expect(JSON.stringify(streamed)).not.toContain('privateKey');
    const [line] = text.trim().split('\n');
    expect(JSON.parse(line!)).toEqual(streamed[0]);
    expect(streamed[0]).toMatchObject({ type: 'auto_start', chainId: '[redacted]', settings: { '[redacted]': 123 } });
  });

  it('keeps a key redacted when its contextual match consumes the colon but not the value', () => {
    const { journal, streamed, disk } = journalWith('r1', ['"privateKey":(?=123)', '"chainId":"c1"']);
    journal.event('auto_start', { chainId: 'c1', settings: { privateKey: 123 } });
    const text = disk();
    expect(text).not.toContain('privateKey');
    expect(JSON.stringify(streamed)).not.toContain('privateKey');
    const [line] = text.trim().split('\n');
    expect(JSON.parse(line!)).toEqual(streamed[0]);
    expect(streamed[0]).toMatchObject({ type: 'auto_start', chainId: '[redacted]', settings: { '[redacted]': 123 } });
  });

  it('keeps an untouched nested __proto__ property when an unrelated field forces the fallback', () => {
    const { journal, streamed, disk } = journalWith('r1', ['"chainId":"c1"']);
    const settings = JSON.parse('{"__proto__":{"polluted":true},"max_rounds":6}') as Record<string, unknown>;
    journal.event('auto_start', { chainId: 'c1', settings });
    const text = disk();
    expect(text).toContain('"settings":{"__proto__":{"polluted":true},"max_rounds":6}');
    const [line] = text.trim().split('\n');
    expect(JSON.parse(line!)).toEqual(streamed[0]);
    const streamedSettings = streamed[0]!.settings as Record<string, unknown>;
    expect(Object.hasOwn(streamedSettings, '__proto__')).toBe(true);
    expect(Object.getPrototypeOf(streamedSettings)).toBe(Object.prototype);
    expect(streamed[0]).toMatchObject({ chainId: '[redacted]' });
  });
});

describe('Redactor.redactWithCoverage', () => {
  it('matches redact and maps a later match over a placeholder back to the original range', () => {
    const redactor = new Redactor(['a\\[redacted:API_TOKEN\\]z', 'q*'], { API_TOKEN: 'secret-value-1' });
    const text = 'xx asecret-value-1z yy';
    const result = redactor.redactWithCoverage(text);
    expect(result.text).toBe(redactor.redact(text).text);
    expect(result.covered).toContainEqual([3, 4 + 'secret-value-1'.length + 1]);
  });
});
