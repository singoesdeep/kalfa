// The `test` gate during the Go port: runs `npm test` (the ~3.5 minute vitest
// suite) only when the working tree changes something on the TypeScript side.
// A Go-only task leaves src/, tests/ and the Node configuration untouched, and
// running the suite for it cost the G1 and G2 goals over two hours of gates.
// Gates see the task's work uncommitted, so `git status` is what it changed.
import { execFileSync } from 'node:child_process';

// Of scripts/, vitest covers only copy-panel-assets.mjs; scripts/parity.mjs, which
// most port tasks edit, is not tested by it and must not pull in the suite.
const PATHS = ['src', 'tests', 'scripts/copy-panel-assets.mjs', 'package.json', 'package-lock.json', 'tsconfig.json', 'vitest.config.ts'];

const changed = execFileSync('git', ['status', '--porcelain', '--', ...PATHS], { encoding: 'utf8' }).trim();
if (!changed) {
  console.log('npm test skipped: no TypeScript-side file changed');
  process.exit(0);
}
console.log(`TypeScript-side changes:\n${changed}`);
try {
  execFileSync('npm', ['test', '--', '--maxWorkers=4', '--minWorkers=1'], { stdio: 'inherit', shell: true });
} catch (err) {
  process.exit(typeof err.status === 'number' ? err.status : 1);
}
