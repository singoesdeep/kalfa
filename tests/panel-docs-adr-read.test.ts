import { afterEach, describe, expect, it, vi } from 'vitest';
import * as fs from 'node:fs';
import { join, normalize } from 'node:path';
import { cleanup, fabricate, panel, put, temp } from './panel-repo.js';

/**
 * Regression test for 20261204-171053:P2:6: an ADR candidate that is a link
 * out of the allowed root must not be opened at all, not merely dropped from
 * the listing after it was read.
 */

vi.mock('node:fs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:fs')>();
  return {
    ...actual,
    openSync: vi.fn(actual.openSync),
    readFileSync: vi.fn(actual.readFileSync),
    realpathSync: Object.assign(vi.fn(actual.realpathSync), { native: actual.realpathSync.native }),
    statSync: vi.fn(actual.statSync),
  };
});

afterEach(async () => {
  const actual = await vi.importActual<typeof fs>('node:fs');
  vi.mocked(fs.openSync).mockImplementation(actual.openSync);
  vi.mocked(fs.readFileSync).mockImplementation(actual.readFileSync);
  vi.mocked(fs.realpathSync).mockImplementation(actual.realpathSync);
  vi.mocked(fs.statSync).mockImplementation(actual.statSync);
  await cleanup();
});

describe('ADR enumeration never reads through a link (20261204-171053:P2:6)', () => {
  it('does not open an ADR-named link that points outside the repository', async () => {
    const { cwd } = fabricate();
    const outside = temp('kalfa-panel-adr-outside-');
    put(outside, 'secret.md', '# 0009. SECRET\n');
    const link = join(cwd, 'docs', 'adr', '0009-evil.md');
    // A junction needs no privilege on Windows; on POSIX the type is ignored.
    fs.symlinkSync(outside, link, 'junction');
    const read = vi.mocked(fs.readFileSync);
    read.mockClear();

    const p = await panel(cwd);
    const docs = await p.get('/api/docs');
    expect(docs.status).toBe(200);
    expect(docs.body.docs.map((d: { path: string }) => d.path)).not.toContain('docs/adr/0009-evil.md');
    expect(docs.body.docs.map((d: { path: string }) => d.path)).toContain('docs/adr/0001-use-a-thing.md');
    expect((await p.get('/api/docs/file?root=repo&path=docs%2Fadr%2F0009-evil.md')).status).toBe(404);
    expect((await p.get('/api/findings')).status).toBe(200);

    const touched = read.mock.calls.map(([path]) => String(path)).filter((path) => path.includes('0009-evil'));
    expect(touched).toEqual([]);
  });

  it('does not open an ADR file symlink or its external Markdown target', async () => {
    const { cwd } = fabricate();
    const outside = temp('kalfa-panel-adr-file-outside-');
    const target = put(outside, 'secret.md', '# 0010. SECRET\n\n- **Status:** accepted\n');
    const adrPath = 'docs/adr/0010-external.md';
    const link = join(cwd, adrPath);
    try {
      fs.symlinkSync(target, link, 'file');
    } catch (error) {
      const { code } = error as NodeJS.ErrnoException;
      if (process.platform !== 'win32' || (code !== 'EPERM' && code !== 'EACCES')) throw error;

      // ADR 0073: preserve real link metadata and model a readable target for this link.
      fs.symlinkSync(outside, link, 'junction');
      const actual = await vi.importActual<typeof fs>('node:fs');
      vi.mocked(fs.realpathSync).mockImplementation((path, options) =>
        actual.realpathSync(String(path) === link ? target : path, options),
      );
      vi.mocked(fs.statSync).mockImplementation((path, options) =>
        actual.statSync(String(path) === link ? target : path, options),
      );
      vi.mocked(fs.readFileSync).mockImplementation((path, options) =>
        actual.readFileSync(String(path) === link ? target : path, options),
      );
      vi.mocked(fs.openSync).mockImplementation((path, flags, mode) =>
        actual.openSync(String(path) === link ? target : path, flags, mode),
      );
    }

    expect(fs.lstatSync(link).isSymbolicLink()).toBe(true);
    expect(fs.realpathSync(link)).toBe(fs.realpathSync(target));
    expect(fs.statSync(link).isFile()).toBe(true);
    expect(fs.readFileSync(link, 'utf8')).toContain('# 0010. SECRET');
    const read = vi.mocked(fs.readFileSync);
    const open = vi.mocked(fs.openSync);
    read.mockClear();
    open.mockClear();

    const p = await panel(cwd);
    const docs = await p.get('/api/docs');
    expect(docs.status).toBe(200);
    expect(docs.body.docs.map((d: { path: string }) => d.path)).not.toContain(adrPath);
    expect(docs.body.docs.map((d: { path: string }) => d.path)).toContain('docs/adr/0001-use-a-thing.md');
    expect((await p.get(`/api/docs/file?root=repo&path=${encodeURIComponent(adrPath)}`)).status).toBe(404);
    expect((await p.get('/api/findings')).status).toBe(200);

    const pathsOpened = [...read.mock.calls, ...open.mock.calls].map(([path]) => normalize(String(path)));
    expect(pathsOpened).not.toContain(link);
    expect(pathsOpened).not.toContain(fs.realpathSync(target));
  });
});
