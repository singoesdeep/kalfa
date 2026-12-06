#!/usr/bin/env node
// Copy the panel's static UI next to the compiled server: src/panel/ui ->
// dist/panel/ui. `tsc` copies no non-TS files, and the published package is
// `dist` only. The destination is removed first, so a file deleted from the
// source does not linger in the build. A destination that overlaps the source
// (the same directory, an ancestor, or a descendant) is refused before
// anything is removed. Compare both the supplied and filesystem-resolved paths,
// and refuse a destination that holds any link followed to reach the source.
//
//   node scripts/copy-panel-assets.mjs [<source> <destination>]
import { cpSync, existsSync, lstatSync, readlinkSync, realpathSync, rmSync } from 'node:fs';
import { basename, dirname, isAbsolute, join, parse, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const [srcArg, destArg] = process.argv.slice(2);
const src = srcArg ? resolve(srcArg) : resolve(root, 'src', 'panel', 'ui');
const dest = destArg ? resolve(destArg) : resolve(root, 'dist', 'panel', 'ui');

// True when `inner` is `outer` or lies beneath it. Windows paths compare
// case-insensitively.
const within = (outer, inner) => {
  const fold = (p) => (process.platform === 'win32' ? p.toLowerCase() : p);
  const rel = relative(fold(outer), fold(inner));
  return rel === '' || (rel !== '..' && !rel.startsWith(`..${sep}`) && !isAbsolute(rel));
};

const overlaps = (a, b) => within(a, b) || within(b, a);

// A new destination can still reach the source through an existing ancestor.
function resolveDestination(path) {
  let ancestor = path;
  const missing = [];
  for (;;) {
    try {
      return join(realpathSync.native(ancestor), ...missing);
    } catch (err) {
      const parent = dirname(ancestor);
      // Realpath can report ENOENT for a dangling link that still occupies the path.
      if (err.code !== 'ENOENT' || parent === ancestor || lstatSync(ancestor, { throwIfNoEntry: false })) {
        throw err;
      }
      missing.unshift(basename(ancestor));
      ancestor = parent;
    }
  }
}

// Every location visited while following `path` one link hop at a time: each
// component as reached, including links and every link along a chain. Removing
// any of them would cut the way to the source.
function traversed(path) {
  const visited = [];
  let hops = 0;
  const walk = (target) => {
    const { root } = parse(target);
    let current = root;
    for (const part of relative(root, target).split(sep).filter(Boolean)) {
      const next = part === '..' ? dirname(current) : join(current, part);
      visited.push(next);
      if (lstatSync(next).isSymbolicLink()) {
        if (++hops > 64) throw new Error(`too many links resolving ${path}`);
        current = walk(resolve(dirname(next), readlinkSync(next)));
      } else {
        current = next;
      }
    }
    return current;
  };
  walk(path);
  return visited;
}

if (!existsSync(src)) {
  process.stderr.write(`copy-panel-assets: no source directory at ${src}\n`);
  process.exit(1);
}
const resolvedDest = resolveDestination(dest);
if (
  overlaps(src, dest) ||
  overlaps(realpathSync.native(src), resolvedDest) ||
  traversed(src).some((p) => within(dest, p) || within(resolvedDest, p))
) {
  process.stderr.write(`copy-panel-assets: destination ${dest} overlaps source ${src}\n`);
  process.exit(1);
}
rmSync(dest, { recursive: true, force: true });
cpSync(src, dest, { recursive: true });
process.stdout.write(`copy-panel-assets: ${src} -> ${dest}\n`);
