import { closeSync, existsSync, openSync, readSync, realpathSync, statSync } from 'node:fs';
import { isAbsolute, join, relative, sep } from 'node:path';
import { HttpError } from '../route.js';

/**
 * Resolve a client-supplied relative path (`/`-separated) inside `root`, or
 * `undefined`.
 *
 * Refused before touching the disk: an empty path, an absolute one (POSIX,
 * drive letter or UNC), a backslash, a NUL, a colon (a drive or an NTFS
 * stream), and any empty, `.` or `..` segment. What is left must still be
 * inside `root` after `realpath` on both sides — so a symlink that points out
 * of the root is refused too — and must be a regular file.
 */
export function confine(root: string, rel: string): string | undefined {
  if (rel === '' || isAbsolute(rel) || /[\\\0:]/.test(rel)) return undefined;
  const segments = rel.split('/');
  if (segments.some((s) => s === '' || s === '.' || s === '..')) return undefined;
  try {
    const realRoot = realpathSync(root);
    const real = realpathSync(join(root, ...segments));
    if (!inside(realRoot, real)) return undefined;
    if (!statSync(real).isFile()) return undefined;
    return real;
  } catch {
    return undefined;
  }
}

/** A writer-named file at its exact relative path, including every ancestor. */
export function confineExact(root: string, rel: string): string | undefined {
  const file = confine(root, rel);
  if (!file) return undefined;
  try {
    return file === join(realpathSync(root), ...rel.split('/')) ? file : undefined;
  } catch {
    return undefined;
  }
}

/** Strictly inside: `root` itself is not inside `root`. */
export function inside(root: string, path: string): boolean {
  const rel = relative(root, path);
  return rel !== '' && rel !== '..' && !rel.startsWith(`..${sep}`) && !isAbsolute(rel);
}

export const notFound = (what: string): HttpError => new HttpError(404, 'not_found', what);

export interface TextFile {
  text: string;
  /** The file's full size in bytes. */
  size: number;
  /** True when only the first `limit` bytes were read. */
  truncated: boolean;
}

/** Read at most `limit` bytes of a file as UTF-8. */
export function readTextCapped(path: string, limit: number): TextFile {
  const size = statSync(path).size;
  const length = Math.min(size, limit);
  const buffer = Buffer.alloc(length);
  const fd = openSync(path, 'r');
  let read = 0;
  try {
    while (read < length) {
      const n = readSync(fd, buffer, read, length - read, read);
      if (n === 0) break;
      read += n;
    }
  } finally {
    closeSync(fd);
  }
  return { text: buffer.subarray(0, read).toString('utf8'), size, truncated: size > limit };
}

export function isDir(path: string): boolean {
  try {
    return existsSync(path) && statSync(path).isDirectory();
  } catch {
    return false;
  }
}

/** A path relative to `root`, `/`-separated whatever the platform. */
export function posixRel(root: string, path: string): string {
  return relative(root, path).split(sep).join('/');
}
