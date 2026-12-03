import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import * as git from '../src/git/git.js';
import { restoreTree } from '../src/runner/lanes.js';
import { uncommittedChanges, uncommittedWarning } from '../src/runner/workspace.js';

/**
 * SPEC R2: `git status --porcelain` parsed once, correctly.
 *
 * The first status line of an unstaged change starts with a space. Trimming
 * the whole output stripped it, so slicing three characters off that line
 * lost the first letter of the path. And without `-z`, git quotes paths with
 * spaces or non-ASCII bytes as octal-escaped C strings.
 */

let dir: string;

const run = (...args: string[]): string =>
  execFileSync('git', args, { cwd: dir, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });

const ODD = 'türkçe dosya.txt';

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'kalfa-gitstatus-'));
  run('init', '-q');
  run('config', 'user.email', 'test@example.com');
  run('config', 'user.name', 'Test');
  run('config', 'core.autocrlf', 'false');
  // Git's default, set so a user's global `core.quotePath false` cannot hide
  // the octal-escaped C strings that porcelain output without `-z` carries.
  run('config', 'core.quotePath', 'true');
  mkdirSync(join(dir, 'docs'), { recursive: true });
  writeFileSync(join(dir, 'docs', 'SPEC.md'), '# spec\n', 'utf8');
  writeFileSync(join(dir, 'src.txt'), 'original\n', 'utf8');
  writeFileSync(join(dir, 'zz.txt'), 'original\n', 'utf8');
  writeFileSync(join(dir, ODD), 'original\n', 'utf8');
  run('add', '.');
  run('commit', '-q', '-m', 'initial');
});

afterEach(() => {
  rmSync(dir, { recursive: true, force: true });
});

describe('statusEntries', () => {
  it('keeps the leading status column of the first line', () => {
    writeFileSync(join(dir, 'src.txt'), 'changed\n', 'utf8');

    expect(git.statusEntries(dir)).toEqual([{ code: ' M', path: 'src.txt' }]);
    expect(git.statusLines(dir)).toEqual([' M src.txt']);
    expect(git.isClean(dir)).toBe(false);
  });

  it('is empty for a clean tree', () => {
    expect(git.statusEntries(dir)).toEqual([]);
    expect(git.isClean(dir)).toBe(true);
  });
});

describe('pendingFiles', () => {
  it('reports the full path of an unstaged modification that sorts first', () => {
    writeFileSync(join(dir, 'src.txt'), 'changed\n', 'utf8');
    writeFileSync(join(dir, 'zz.txt'), 'changed\n', 'utf8');

    expect(git.pendingFiles(dir)).toEqual(['src.txt', 'zz.txt']);
  });

  it('returns a path with a space and non-ASCII characters as it is on disk', () => {
    writeFileSync(join(dir, ODD), 'changed\n', 'utf8');

    const files = git.pendingFiles(dir);
    expect(files).toEqual([ODD]);
    expect(existsSync(join(dir, files[0]!))).toBe(true);
  });

  it('reports the new path of a rename', () => {
    run('mv', 'zz.txt', 'renamed.txt');

    expect(git.pendingFiles(dir)).toEqual(['renamed.txt']);
    expect(git.statusEntries(dir)).toEqual([{ code: 'R ', path: 'renamed.txt', origPath: 'zz.txt' }]);
  });

  // Review finding 20261203-124337:R2:3: the plain rename above passed with
  // the old line-slicing parser too; a quoted destination does not.
  it('reports the new path of a rename whose destination has a space and non-ASCII characters', () => {
    run('mv', 'zz.txt', `renamed ${ODD}`);

    const files = git.pendingFiles(dir);
    expect(files).toEqual([`renamed ${ODD}`]);
    expect(existsSync(join(dir, files[0]!))).toBe(true);
    expect(git.statusEntries(dir)).toEqual([{ code: 'R ', path: `renamed ${ODD}`, origPath: 'zz.txt' }]);
  });
});

describe('restoreTree', () => {
  it('restores an unstaged modification that sorts first', () => {
    const before = new Set(git.statusLines(dir));
    writeFileSync(join(dir, 'src.txt'), 'changed by a gate\n', 'utf8');

    restoreTree(dir, before);

    expect(readFileSync(join(dir, 'src.txt'), 'utf8')).toBe('original\n');
    expect(git.isClean(dir)).toBe(true);
  });

  it('restores a file whose name has a space and non-ASCII characters', () => {
    const before = new Set(git.statusLines(dir));
    writeFileSync(join(dir, ODD), 'changed by a gate\n', 'utf8');
    writeFileSync(join(dir, `new ${ODD}`), 'created by a gate\n', 'utf8');

    restoreTree(dir, before);

    expect(readFileSync(join(dir, ODD), 'utf8')).toBe('original\n');
    expect(existsSync(join(dir, `new ${ODD}`))).toBe(false);
    expect(git.isClean(dir)).toBe(true);
  });

  it('leaves alone what was already there before', () => {
    writeFileSync(join(dir, 'src.txt'), 'the user\'s own edit\n', 'utf8');
    const before = new Set(git.statusLines(dir));
    writeFileSync(join(dir, 'zz.txt'), 'changed by a gate\n', 'utf8');

    restoreTree(dir, before);

    expect(readFileSync(join(dir, 'src.txt'), 'utf8')).toBe('the user\'s own edit\n');
    expect(readFileSync(join(dir, 'zz.txt'), 'utf8')).toBe('original\n');
  });
});

describe('uncommittedWarning', () => {
  it('names docs/SPEC.md when it is modified and unstaged', () => {
    writeFileSync(join(dir, 'docs', 'SPEC.md'), '# spec, edited\n', 'utf8');

    const warning = uncommittedWarning(uncommittedChanges(dir));

    expect(warning).toContain('The agents will not see docs/SPEC.md.');
    expect(warning).toContain('   M docs/SPEC.md\n');
  });

  it('leaves out a tracked .kalfa file modified and unstaged, even when it sorts first', () => {
    mkdirSync(join(dir, '.kalfa'), { recursive: true });
    writeFileSync(join(dir, '.kalfa', 'old.json'), '{}\n', 'utf8');
    run('add', '-f', '.kalfa/old.json');
    run('commit', '-q', '-m', 'state committed before the ignore file existed');
    writeFileSync(join(dir, '.kalfa', 'old.json'), '{"changed":true}\n', 'utf8');
    writeFileSync(join(dir, 'zz.txt'), 'changed\n', 'utf8');

    expect(uncommittedChanges(dir)).toEqual([{ code: ' M', path: 'zz.txt' }]);
  });

  it('keeps a staged rename of docs/SPEC.md into .kalfa/, since it removes a project file', () => {
    mkdirSync(join(dir, '.kalfa'), { recursive: true });
    run('mv', 'docs/SPEC.md', '.kalfa/SPEC.md');

    expect(uncommittedChanges(dir)).toEqual([
      { code: 'R ', path: '.kalfa/SPEC.md', origPath: 'docs/SPEC.md' },
    ]);
    expect(uncommittedWarning(uncommittedChanges(dir))).toContain('docs/SPEC.md -> .kalfa/SPEC.md');
  });

  // Review finding 20261203-134720:F1.7:1: git separates path components with
  // `/` on every platform, so on POSIX `.kalfa\SPEC.md` is a root-level
  // project file. Read as `.kalfa/SPEC.md`, the rename looked wholly internal.
  it.skipIf(process.platform === 'win32')(
    'keeps a staged rename into .kalfa/ from a root file whose name holds a backslash',
    () => {
      mkdirSync(join(dir, '.kalfa'), { recursive: true });
      writeFileSync(join(dir, '.kalfa\\SPEC.md'), '# spec\n', 'utf8');
      run('--literal-pathspecs', 'add', '.kalfa\\SPEC.md');
      run('commit', '-q', '-m', 'a root file named with a backslash');
      run('--literal-pathspecs', 'mv', '.kalfa\\SPEC.md', '.kalfa/SPEC.md');

      expect(uncommittedChanges(dir)).toEqual([
        { code: 'R ', path: '.kalfa/SPEC.md', origPath: '.kalfa\\SPEC.md' },
      ]);
    },
  );

  it('still leaves out a staged rename that stays inside .kalfa/', () => {
    mkdirSync(join(dir, '.kalfa'), { recursive: true });
    writeFileSync(join(dir, '.kalfa', 'old.json'), '{}\n', 'utf8');
    run('add', '-f', '.kalfa/old.json');
    run('commit', '-q', '-m', 'state committed before the ignore file existed');
    run('mv', '.kalfa/old.json', '.kalfa/new.json');

    expect(uncommittedChanges(dir)).toEqual([]);
  });
});

describe('formatStatusLine', () => {
  it('prints ordinary paths, spaces and non-ASCII included, as they are', () => {
    expect(git.formatStatusLine({ code: '??', path: ODD })).toBe(`?? ${ODD}`);
    expect(git.formatStatusLine({ code: 'R ', path: 'b.txt', origPath: 'a.txt' })).toBe('R  a.txt -> b.txt');
  });

  it('quotes a path with a line break, so one entry never reads as two lines', () => {
    const one = [git.formatStatusLine({ code: '??', path: 'one\n?? two' })];
    const two = [git.formatStatusLine({ code: '??', path: 'one' }), git.formatStatusLine({ code: '??', path: 'two' })];
    expect(one).toEqual(['?? "one\\n?? two"']);
    expect(one.join('\n')).not.toBe(two.join('\n'));
  });

  it('quotes a path holding the rename separator, so the boundary stays unambiguous', () => {
    const a = git.formatStatusLine({ code: 'R ', path: 'c', origPath: 'a -> b' });
    const b = git.formatStatusLine({ code: 'R ', path: 'b -> c', origPath: 'a' });
    expect(a).toBe('R  "a -> b" -> c');
    expect(b).toBe('R  a -> "b -> c"');
  });

  it('quotes a path that could make the rename separator straddle the boundary', () => {
    const a = git.formatStatusLine({ code: 'R ', path: ' b', origPath: 'a ->' });
    const b = git.formatStatusLine({ code: 'R ', path: '->  b', origPath: 'a' });
    expect(a).not.toBe(b);
    expect(a).toBe('R  "a ->" ->  b');
    expect(b).toBe('R  a -> "->  b"');
  });

  it('escapes quotes, backslashes and other control bytes the way git does', () => {
    expect(git.formatStatusLine({ code: '??', path: 'q"b\\t\x01' })).toBe('?? "q\\"b\\\\t\\001"');
  });
});
