import { afterEach, describe, expect, it, vi } from 'vitest';
import * as fs from 'node:fs';
import { join } from 'node:path';
import { cleanup, fabricate, panel, put, temp } from './panel-repo.js';

/**
 * Regression test for 20261204-171053:P2:6: an ADR candidate that is a link
 * out of the allowed root must not be opened at all, not merely dropped from
 * the listing after it was read. `readFileSync` is spied on to see the read.
 */

vi.mock('node:fs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:fs')>();
  return { ...actual, readFileSync: vi.fn(actual.readFileSync) };
});

afterEach(cleanup);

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
});
