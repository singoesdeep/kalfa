import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { headToken, probeCli, resolveExecutable, runDoctor } from '../src/doctor/doctor.js';
import type { Check, ProbeResult } from '../src/doctor/doctor.js';

describe('headToken', () => {
  it('extracts the first word of a simple command', () => {
    expect(headToken('npm run typecheck')).toBe('npm');
  });

  it('trims surrounding whitespace', () => {
    expect(headToken('  pytest -q  ')).toBe('pytest');
  });

  it('stops at a pipe', () => {
    expect(headToken('tsc --noEmit | tee log')).toBe('tsc');
  });

  it('returns undefined for an inline env assignment', () => {
    expect(headToken('CI=1 npm test')).toBeUndefined();
  });

  it('returns undefined for a quoted head token', () => {
    expect(headToken('"C:/Program Files/x/tsc.exe"')).toBeUndefined();
  });

  it('returns undefined for the empty string', () => {
    expect(headToken('')).toBeUndefined();
  });

  it('returns undefined for a whitespace-only string', () => {
    expect(headToken('   ')).toBeUndefined();
  });

  it('does not choke on a $ in a later token', () => {
    expect(headToken('echo $HOME')).toBe('echo');
  });

  it('keeps a relative path token intact', () => {
    expect(headToken('./scripts/check.sh')).toBe('./scripts/check.sh');
  });
});

describe('resolveExecutable', () => {
  let dir: string;
  const originalPath = process.env.PATH;

  afterEach(() => {
    if (dir) rmSync(dir, { recursive: true, force: true });
    process.env.PATH = originalPath;
  });

  it('resolves a relative path token to an existing file', () => {
    dir = mkdtempSync(join(tmpdir(), 'kalfa-doctor-'));
    const file = join(dir, 'tool.txt');
    writeFileSync(file, 'x');
    const result = resolveExecutable('./tool.txt', dir);
    expect(result).toBe(join(dir, 'tool.txt'));
  });

  it('returns undefined when the path token points at a directory', () => {
    dir = mkdtempSync(join(tmpdir(), 'kalfa-doctor-'));
    const sub = join(dir, 'subdir');
    mkdirSync(sub);
    expect(resolveExecutable('./subdir', dir)).toBeUndefined();
  });

  it('returns undefined for an unknown token when PATH is empty', () => {
    dir = mkdtempSync(join(tmpdir(), 'kalfa-doctor-'));
    process.env.PATH = '';
    expect(resolveExecutable('definitely-not-a-real-binary', dir)).toBeUndefined();
  });

  it('finds a file placed in a directory prepended to PATH', () => {
    dir = mkdtempSync(join(tmpdir(), 'kalfa-doctor-'));
    if (process.platform === 'win32') {
      const file = join(dir, 'mytool.CMD');
      writeFileSync(file, '@echo off');
      process.env.PATH = dir + delimiter + (originalPath ?? '');
      expect(resolveExecutable('mytool', dir)).toBe(file);
    } else {
      const file = join(dir, 'mytool');
      writeFileSync(file, '#!/bin/sh\n');
      process.env.PATH = dir + delimiter + (originalPath ?? '');
      expect(resolveExecutable('mytool', dir)).toBe(file);
    }
  });

  it('resolves a relative PATH entry against cwd and returns an absolute path', () => {
    dir = mkdtempSync(join(tmpdir(), 'kalfa-doctor-'));
    const sub = join(dir, 'bin');
    mkdirSync(sub);
    if (process.platform === 'win32') {
      const file = join(sub, 'mytool.CMD');
      writeFileSync(file, '@echo off');
      process.env.PATH = 'bin' + delimiter + (originalPath ?? '');
      const result = resolveExecutable('mytool', dir);
      expect(result).toBe(file);
    } else {
      const file = join(sub, 'mytool');
      writeFileSync(file, '#!/bin/sh\n');
      process.env.PATH = 'bin' + delimiter + (originalPath ?? '');
      const result = resolveExecutable('mytool', dir);
      expect(result).toBe(file);
    }
  });
});

describe('probeCli', () => {
  it('resolves with found: false for a nonexistent binary', async () => {
    const result = await probeCli('kalfa-definitely-not-a-real-binary-xyz');
    expect(result).toEqual({ found: false });
  });

  it(
    'resolves with found: true and a version string for node',
    async () => {
      const result = await probeCli('node');
      expect(result.found).toBe(true);
      expect(result.version).toBeDefined();
      expect(result.version?.startsWith('v')).toBe(true);
    },
    20000,
  );

  it('resolves with found: false instead of rejecting when spawn throws synchronously', async () => {
    // A NUL byte makes Node's spawn() throw synchronously inside the
    // Promise executor rather than emitting an 'error' event.
    const result = await probeCli(`bad${String.fromCharCode(0)}binary`);
    expect(result).toEqual({ found: false });
  });
});

describe('runDoctor git-clean check and .kalfa/ state', () => {
  let repo: string;

  const git = (...args: string[]): string =>
    execFileSync('git', args, { cwd: repo, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });

  const gitClean = async (): Promise<Check> => {
    const report = await runDoctor({ cwd: repo, probe: async () => ({ found: false }) });
    const check = report.checks.find((c) => c.id === 'git-clean');
    if (!check) throw new Error('no git-clean check in the doctor report');
    return check;
  };

  afterEach(() => {
    rmSync(repo, { recursive: true, force: true });
  });

  const makeRepo = (): void => {
    repo = mkdtempSync(join(tmpdir(), 'kalfa-doctor-clean-'));
    git('init', '-q');
    git('config', 'user.email', 'test@example.com');
    git('config', 'user.name', 'Test');
    git('config', 'core.autocrlf', 'false');
    mkdirSync(join(repo, 'docs'), { recursive: true });
    mkdirSync(join(repo, '.kalfa'), { recursive: true });
    writeFileSync(join(repo, 'docs', 'SPEC.md'), '# spec\n', 'utf8');
    writeFileSync(join(repo, '.kalfa', 'old.json'), '{}\n', 'utf8');
    git('add', '-f', '.');
    git('commit', '-q', '-m', 'state committed before the ignore file existed');
  };

  it('reports ok when the only change is an unstaged edit to a tracked .kalfa/ file', async () => {
    makeRepo();
    // An unstaged edit's status line starts with a space; slicing the path
    // off a trimmed first line read it as "kalfa/old.json" and failed.
    writeFileSync(join(repo, '.kalfa', 'old.json'), '{"changed":true}\n', 'utf8');

    const check = await gitClean();

    expect(check.status).toBe('ok');
    expect(check.detail).toBe('clean');
  });

  it('fails on a staged rename of a project file into .kalfa/', async () => {
    makeRepo();
    git('mv', 'docs/SPEC.md', '.kalfa/SPEC.md');

    const check = await gitClean();

    expect(check.status).toBe('fail');
    expect(check.detail).toBe('1 uncommitted change');
    expect(check.lines?.join('\n')).toContain('docs/SPEC.md -> .kalfa/SPEC.md');
  });

  it('fails on a staged rename of a tracked .kalfa/ file out into docs/', async () => {
    makeRepo();
    // The formatted line is "R  .kalfa/old.json -> docs/old.json": a filter
    // on the sliced line text sees a path starting with ".kalfa/" and drops
    // a change that puts a new file into the project.
    git('mv', '.kalfa/old.json', 'docs/old.json');

    const check = await gitClean();

    expect(check.status).toBe('fail');
    expect(check.detail).toBe('1 uncommitted change');
    expect(check.lines?.join('\n')).toContain('.kalfa/old.json -> docs/old.json');
  });
});
