import { lstatSync } from 'node:fs';
import { isAbsolute, join, relative, resolve, sep } from 'node:path';

/** Validate a generated path before any mkdir, truncation or append. */
export function checkedTreePath(root: string, file: string, kind: 'file' | 'directory' = 'file'): string {
  const path = resolve(root, file);
  const rel = relative(root, path);
  if (!rel || rel === '..' || rel.startsWith(`..${sep}`) || isAbsolute(rel)) {
    throw new Error(`generated path is outside the worktree: ${file}`);
  }

  const parts = rel.split(sep);
  let current = root;
  for (const [index, part] of parts.entries()) {
    current = join(current, part);
    const stat = lstatSync(current, { throwIfNoEntry: false });
    if (!stat) break;
    if (stat.isSymbolicLink()) throw new Error(`generated path contains a symbolic link: ${rel}`);
    const directory = index < parts.length - 1 || kind === 'directory';
    if (directory ? !stat.isDirectory() : !stat.isFile() || stat.nlink !== 1) {
      throw new Error(`generated path is not a ${directory ? 'directory' : 'regular file with one link'}: ${rel}`);
    }
  }
  return path;
}
