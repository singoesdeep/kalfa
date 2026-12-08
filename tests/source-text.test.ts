import { readdirSync, readFileSync } from 'node:fs';
import { join, relative, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';

const SRC = fileURLToPath(new URL('../src/', import.meta.url));

function tsFiles(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) return tsFiles(path);
    return entry.isFile() && entry.name.endsWith('.ts') ? [path] : [];
  });
}

describe('source text', () => {
  it('has no NUL byte in any .ts file under src/ (20261206-153903:F1.5:3)', () => {
    const files = tsFiles(SRC);
    expect(files.length).toBeGreaterThan(0);
    const offending = files
      .filter((file) => readFileSync(file).includes(0))
      .map((file) => relative(SRC, file).split(sep).join('/'));
    expect(offending, `.ts files under src/ containing a NUL byte: ${offending.join(', ')}`).toEqual([]);
  });
});
