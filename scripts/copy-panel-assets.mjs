#!/usr/bin/env node
// Copy the panel's static UI next to the compiled server: src/panel/ui ->
// dist/panel/ui. `tsc` copies no non-TS files, and the published package is
// `dist` only. The destination is removed first, so a file deleted from the
// source does not linger in the build.
//
//   node scripts/copy-panel-assets.mjs [<source> <destination>]
import { cpSync, existsSync, rmSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const [srcArg, destArg] = process.argv.slice(2);
const src = srcArg ? resolve(srcArg) : resolve(root, 'src', 'panel', 'ui');
const dest = destArg ? resolve(destArg) : resolve(root, 'dist', 'panel', 'ui');

if (!existsSync(src)) {
  process.stderr.write(`copy-panel-assets: no source directory at ${src}\n`);
  process.exit(1);
}
rmSync(dest, { recursive: true, force: true });
cpSync(src, dest, { recursive: true });
process.stdout.write(`copy-panel-assets: ${src} -> ${dest}\n`);
