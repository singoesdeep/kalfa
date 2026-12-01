import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { applyAdrRenumbering } from '../src/adr/adr.js';
import { renumberAdrs, rewriteAdrReferences } from '../src/runner/lanes.js';

// A read failure other than "it is gone" cannot be staged portably (chmod does
// nothing on Windows), so readFileSync is wrapped: a path ending in
// `failRead.suffix` fails with `failRead.code`. Every other call is the real one.
const failRead = vi.hoisted(() => ({ suffix: '', code: '' }));
vi.mock('node:fs', async (importOriginal) => {
  const fs = await importOriginal<typeof import('node:fs')>();
  const readFileSync = ((path: Parameters<typeof fs.readFileSync>[0], ...rest: unknown[]) => {
    if (failRead.suffix && String(path).replace(/\\/g, '/').endsWith(failRead.suffix)) {
      throw Object.assign(new Error(`${failRead.code}: staged failure, open '${String(path)}'`), { code: failRead.code });
    }
    return (fs.readFileSync as (...a: unknown[]) => unknown)(path, ...rest);
  }) as typeof fs.readFileSync;
  return { ...fs, default: { ...fs, readFileSync }, readFileSync };
});

describe('applyAdrRenumbering', () => {
  const map = [{ from: '0007-cache.md', to: '0009-cache.md' }];

  it('rewrites each reference form the spec names', () => {
    expect(applyAdrRenumbering('see ADR 0007.', map)).toBe('see ADR 0009.');
    expect(applyAdrRenumbering('// (ADR-0007)', map)).toBe('// (ADR-0009)');
    expect(applyAdrRenumbering('docs/adr/0007-cache.md', map)).toBe('docs/adr/0009-cache.md');
    expect(applyAdrRenumbering('[why](./0007-cache.md)', map)).toBe('[why](./0009-cache.md)');
    expect(applyAdrRenumbering('[why](0007-cache.md#context)', map)).toBe('[why](0009-cache.md#context)');
    expect(applyAdrRenumbering('[why](../docs/adr/0007-cache.md)', map)).toBe('[why](../docs/adr/0009-cache.md)');
    // Sentence punctuation after a path is not part of the slug.
    expect(applyAdrRenumbering('See docs/adr/0007-cache.md.', map)).toBe('See docs/adr/0009-cache.md.');
    expect(applyAdrRenumbering('In adr/0007-cache, then.', map)).toBe('In adr/0009-cache, then.');
    expect(applyAdrRenumbering('In adr/0007-cache.', map)).toBe('In adr/0009-cache.');
  });

  it('leaves bare four-digit numbers and longer numbers alone', () => {
    const code = 'const port = 0007;\nconst year = "0007";\nADR 00071\nissue #0007\n';
    expect(applyAdrRenumbering(code, map)).toBe(code);
  });

  it('does not chain when one new number is another old one', () => {
    const chain = [
      { from: '0001-a.md', to: '0002-a.md' },
      { from: '0002-b.md', to: '0003-b.md' },
    ];
    expect(applyAdrRenumbering('ADR 0001 then ADR 0002, [a](adr/0001-a.md)', chain)).toBe(
      'ADR 0002 then ADR 0003, [a](adr/0002-a.md)',
    );
  });

  it('leaves a path or link to a different record with the same number', () => {
    expect(applyAdrRenumbering('[other](0007-queue.md) and adr/0007-queue.md', map)).toBe(
      '[other](0007-queue.md) and adr/0007-queue.md',
    );
  });

  it('accepts bare numbers as the map, and an empty map changes nothing', () => {
    expect(applyAdrRenumbering('ADR 0007 and adr/0007-x.md', [{ from: '0007', to: '0009' }])).toBe(
      'ADR 0009 and adr/0009-x.md',
    );
    expect(applyAdrRenumbering('ADR 0007', [])).toBe('ADR 0007');
  });
});

describe('rewriteAdrReferences: a lane landing on a run branch that took its number', () => {
  let base: string;
  let lane: string;
  let run: string;
  const git = (args: string[]): string => execFileSync('git', args, { cwd: lane, encoding: 'utf8' }).trim();
  const put = (dir: string, rel: string, content: string | Buffer): void => {
    mkdirSync(join(dir, rel, '..'), { recursive: true });
    writeFileSync(join(dir, rel), content);
  };
  const read = (rel: string): string => readFileSync(join(lane, rel), 'utf8');

  beforeEach(() => {
    base = mkdtempSync(join(tmpdir(), 'kalfa adr '));
    lane = join(base, 'lane');
    run = join(base, 'run');
    execFileSync('git', ['init', '-q', lane]);
    git(['config', 'user.email', 'test@example.com']);
    git(['config', 'user.name', 'Test']);
    git(['config', 'commit.gpgsign', 'false']);
    git(['config', 'core.autocrlf', 'false']);
    put(lane, 'src/untouched.ts', '// older work, per ADR 0001\n');
    put(lane, 'src/mod.ts', 'export const x = 1;\n');
    git(['add', '.']);
    git(['commit', '-q', '-m', 'base']);
    // The run branch, meanwhile, landed another lane's 0001.
    put(run, 'docs/adr/0001-a.md', '# 0001. A\n\n- **Status:** accepted\n');
  });

  afterEach(() => {
    rmSync(base, { recursive: true, force: true });
  });

  it('rewrites references in files the lane changed, and nothing else', () => {
    const baseSha = git(['rev-parse', 'HEAD']);
    // The lane was told 0001 and 0002 for its two decisions.
    put(lane, 'docs/adr/0001-b.md', '# 0001. B\n\n- **Status:** accepted\n\nsee 0002\n');
    put(lane, 'docs/adr/0002-c.md', '# 0002. C\n\n- **Status:** accepted\n\nrefines 0001\n');
    // A tracked file it modified, with a source comment and a bare number.
    put(lane, 'src/mod.ts', '// per ADR-0001 and ADR 0002\nexport const x = 1;\nconst timeout = 0001;\n');
    // An untracked file in a new directory, with links to its record and to the run's.
    put(lane, 'notes/why.md', 'See [C](../docs/adr/0002-c.md); unrelated: [A](../docs/adr/0001-a.md).\n');
    // Binary content is never rewritten.
    put(lane, 'assets/blob.bin', Buffer.from('\0\0ADR 0001', 'utf8'));
    // Nor is text that is not UTF-8: its other bytes would not survive.
    const latin1 = Buffer.from('café ADR 0001\n', 'latin1');
    put(lane, 'docs/latin1.txt', latin1);
    // Committed in the lane since its base: still part of what the lane changed.
    put(lane, 'docs/committed.md', 'Per ADR 0002.\n');
    git(['add', 'docs/committed.md']);
    git(['commit', '-q', '-m', 'lane work']);

    const renumbered = renumberAdrs(lane, run);
    expect(renumbered).toEqual([
      { from: '0001-b.md', to: '0002-b.md' },
      { from: '0002-c.md', to: '0003-c.md' },
    ]);
    const rewritten = rewriteAdrReferences(lane, baseSha, renumbered);

    expect(rewritten).toEqual(['docs/committed.md', 'notes/why.md', 'src/mod.ts']);
    expect(read('src/mod.ts')).toBe('// per ADR-0002 and ADR 0003\nexport const x = 1;\nconst timeout = 0001;\n');
    expect(read('notes/why.md')).toBe(
      'See [C](../docs/adr/0003-c.md); unrelated: [A](../docs/adr/0001-a.md).\n',
    );
    expect(read('docs/committed.md')).toBe('Per ADR 0003.\n');
    // Not the lane's change: left as it was.
    expect(read('src/untouched.ts')).toBe('// older work, per ADR 0001\n');
    expect(readFileSync(join(lane, 'assets/blob.bin'))).toEqual(Buffer.from('\0\0ADR 0001', 'utf8'));
    expect(readFileSync(join(lane, 'docs/latin1.txt'))).toEqual(latin1);
    // The records were rewritten once, by renumberAdrs, and not chained by this pass.
    expect(read('docs/adr/0002-b.md')).toContain('see 0003');
    expect(read('docs/adr/0003-c.md')).toContain('refines 0002');
    expect(read('docs/adr/0003-c.md')).toMatch(/^# 0003\. C/);
  });

  it('never follows a symlink the lane added, inside the lane or out', (ctx) => {
    const baseSha = git(['rev-parse', 'HEAD']);
    // A file outside the lane worktree, and one inside it the lane did not change.
    const outsideDir = join(base, 'outside');
    const outside = join(outsideDir, 'outside.md');
    put(outsideDir, 'outside.md', 'Per ADR 0001.\n');
    const outsideBefore = readFileSync(outside);
    const untouchedBefore = readFileSync(join(lane, 'src/untouched.ts'));
    try {
      symlinkSync(outside, join(lane, 'out-link.md'), 'file');
      symlinkSync(join(lane, 'src/untouched.ts'), join(lane, 'src/in-link.ts'), 'file');
      // A directory link: whatever git lists under it resolves outside the lane.
      symlinkSync(outsideDir, join(lane, 'dir-link'), 'junction');
    } catch {
      ctx.skip(); // no symlink privilege on this machine
    }
    put(lane, 'docs/adr/0001-b.md', '# 0001. B\n\n- **Status:** accepted\n');
    put(lane, 'src/mod.ts', '// per ADR 0001\n');

    const renumbered = renumberAdrs(lane, run);
    const rewritten = rewriteAdrReferences(lane, baseSha, renumbered);

    expect(rewritten).toEqual(['src/mod.ts']);
    expect(read('src/mod.ts')).toBe('// per ADR 0002\n');
    // Every target is byte-for-byte what it was.
    expect(readFileSync(outside)).toEqual(outsideBefore);
    expect(readFileSync(join(lane, 'src/untouched.ts'))).toEqual(untouchedBefore);
  });

  it('skips a file the lane deleted', () => {
    put(lane, 'src/gone.ts', '// per ADR 0001\n');
    git(['add', '-A']);
    git(['commit', '-q', '-m', 'gone']);
    const baseSha = git(['rev-parse', 'HEAD']);
    rmSync(join(lane, 'src/gone.ts'));
    put(lane, 'docs/adr/0001-b.md', '# 0001. B\n\n- **Status:** accepted\n');
    put(lane, 'src/mod.ts', '// per ADR 0001\n');

    const renumbered = renumberAdrs(lane, run);
    expect(rewriteAdrReferences(lane, baseSha, renumbered)).toEqual(['src/mod.ts']);
  });

  it('propagates a read failure that is not a deletion, naming the path', () => {
    const baseSha = git(['rev-parse', 'HEAD']);
    put(lane, 'docs/adr/0001-b.md', '# 0001. B\n\n- **Status:** accepted\n');
    put(lane, 'src/locked.ts', '// per ADR 0001\n');
    const renumbered = renumberAdrs(lane, run);
    failRead.suffix = 'src/locked.ts';
    failRead.code = 'EACCES';
    try {
      expect(() => rewriteAdrReferences(lane, baseSha, renumbered)).toThrow(/src\/locked\.ts.*EACCES/);
    } finally {
      failRead.suffix = '';
      failRead.code = '';
    }
    // Nothing was silently left half-done: the file still cites the old number.
    expect(read('src/locked.ts')).toBe('// per ADR 0001\n');
  });

  it('does nothing when nothing was renumbered', () => {
    const baseSha = git(['rev-parse', 'HEAD']);
    put(lane, 'src/mod.ts', '// ADR 0001\n');
    expect(rewriteAdrReferences(lane, baseSha, [])).toEqual([]);
    expect(read('src/mod.ts')).toBe('// ADR 0001\n');
  });
});
