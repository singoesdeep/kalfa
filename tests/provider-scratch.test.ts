import { describe, expect, it } from 'vitest';
import { existsSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { removeScratch } from '../src/agents/provider.js';

describe('removeScratch', () => {
  it('removes the directory', () => {
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-scratch-'));
    writeFileSync(join(dir, 'last-message.txt'), 'x');
    removeScratch(dir);
    expect(existsSync(dir)).toBe(false);
  });

  it('does not throw when removal fails (EPERM on Windows while a file is still held open)', () => {
    let calls = 0;
    const failing = ((..._args: unknown[]) => {
      calls++;
      throw Object.assign(new Error("EPERM, Permission denied: 'C:\Temp\kalfa-x'"), { code: 'EPERM' });
    }) as never;
    expect(() => removeScratch('C:\Temp\kalfa-x', failing)).not.toThrow();
    expect(calls).toBe(1);
  });
});
