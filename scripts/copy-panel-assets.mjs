#!/usr/bin/env node
// Copy the panel's static UI next to the compiled server: src/panel/ui ->
// dist/panel/ui. `tsc` copies no non-TS files, and the published package is
// `dist` only. The destination is removed first, so a file deleted from the
// source does not linger in the build. A destination that overlaps the source
// (the same directory, an ancestor, or a descendant) is refused before
// anything is removed. Compare both the supplied and filesystem-resolved paths.
//
//   node scripts/copy-panel-assets.mjs [<source> <destination>]
import { cpSync, existsSync, lstatSync, realpathSync, rmSync } from 'node:fs';
import { basename, dirname, isAbsolute, join, relative, resolve, sep } from 'node:path';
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

if (!existsSync(src)) {
  process.stderr.write(`copy-panel-assets: no source directory at ${src}\n`);
  process.exit(1);
}
if (overlaps(src, dest) || overlaps(realpathSync.native(src), resolveDestination(dest))) {
  process.stderr.write(`copy-panel-assets: destination ${dest} overlaps source ${src}\n`);
  process.exit(1);
}
rmSync(dest, { recursive: true, force: true });
cpSync(src, dest, { recursive: true });
process.stdout.write(`copy-panel-assets: ${src} -> ${dest}\n`);
