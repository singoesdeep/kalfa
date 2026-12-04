import { createHash, randomBytes, timingSafeEqual } from 'node:crypto';
import { realpathSync, statSync } from 'node:fs';
import { isAbsolute, join, relative, sep } from 'node:path';

/**
 * The panel's defences. A server that can start commands on this machine is a
 * remote-code-execution hole unless every one of these holds; see
 * docs/PANEL.md, P1 "Security".
 */

/** The only address the panel ever listens on. There is no option to change it. */
export const LOOPBACK = '127.0.0.1';

/** Headers every response carries, whatever its status. */
export const SECURITY_HEADERS: Readonly<Record<string, string>> = {
  'Content-Security-Policy':
    "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
  'X-Content-Type-Options': 'nosniff',
  'Referrer-Policy': 'no-referrer',
};

/** A per-launch token: 256 bits from the system CSPRNG, URL-safe. */
export function createToken(): string {
  return randomBytes(32).toString('base64url');
}

/**
 * Constant-time token comparison. Both sides are hashed first, so the
 * comparison takes the same time whatever the length of the guess —
 * `timingSafeEqual` itself throws on a length mismatch, which would leak it.
 */
export function tokenMatches(expected: string, given: string | undefined | null): boolean {
  if (typeof given !== 'string' || given.length === 0) return false;
  const a = createHash('sha256').update(expected, 'utf8').digest();
  const b = createHash('sha256').update(given, 'utf8').digest();
  return timingSafeEqual(a, b);
}

/**
 * The Host header must name this server by its loopback address or by
 * `localhost`, with the port it is listening on. Anything else is a page on
 * another name that resolved to us — DNS rebinding — and gets 403.
 */
export function hostAllowed(host: string | undefined, port: number): boolean {
  if (!host) return false;
  const h = host.toLowerCase();
  return h === `${LOOPBACK}:${port}` || h === `localhost:${port}`;
}

/**
 * A request without an Origin header (a same-origin GET, curl) is allowed; a
 * request whose Origin is anything but the panel's own is refused.
 *
 * `127.0.0.1` and `localhost` are different origins to a browser, so when the
 * request's (already validated) `host` is given, the Origin must be the one
 * that Host names: a page on `http://localhost:<port>` may not drive a request
 * sent to `127.0.0.1:<port>`, and the other way round. The server always
 * passes it.
 */
export function originAllowed(origin: string | undefined, port: number, host?: string): boolean {
  if (origin === undefined) return true;
  const o = origin.toLowerCase();
  const own = o === `http://${LOOPBACK}:${port}` || o === `http://localhost:${port}`;
  if (!own) return false;
  return host === undefined || o === `http://${host.toLowerCase()}`;
}

/**
 * Resolve a request path to a file inside `root`, or `undefined`.
 *
 * Refused before touching the disk: a path that does not decode, or that
 * contains a backslash, a NUL, a colon (a drive letter or an NTFS stream), an
 * empty segment (`//` — an absolute path once joined on some platforms) or a
 * `.`/`..` segment, raw or percent-encoded. What is left is joined onto the
 * root and must still be inside it after following symlinks, and be a file.
 *
 * `rawPath` is the request target's path, query string already removed.
 */
export function resolveInside(root: string, rawPath: string): string | undefined {
  if (!rawPath.startsWith('/') || rawPath.includes('\\')) return undefined;

  let decoded: string;
  try {
    decoded = decodeURIComponent(rawPath);
  } catch {
    return undefined;
  }
  if (/[\\\0:]/.test(decoded)) return undefined;

  let rel = decoded.slice(1);
  if (rel === '' || rel.endsWith('/')) rel += 'index.html';
  const segments = rel.split('/');
  if (segments.some((s) => s === '' || s === '.' || s === '..')) return undefined;

  const candidate = join(root, ...segments);
  if (!contained(root, candidate)) return undefined;

  try {
    const realRoot = realpathSync(root);
    const real = realpathSync(candidate);
    if (!contained(realRoot, real)) return undefined;
    if (!statSync(real).isFile()) return undefined;
    return real;
  } catch {
    return undefined;
  }
}

function contained(root: string, path: string): boolean {
  const rel = relative(root, path);
  return rel !== '' && !rel.startsWith(`..${sep}`) && rel !== '..' && !isAbsolute(rel);
}
