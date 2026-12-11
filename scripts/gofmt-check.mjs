// Fail when any Go source under cmd/ or internal/ is not gofmt-formatted.
// `gofmt -l .` would walk node_modules, so only the Go trees are listed.
import { execFileSync } from 'node:child_process';
import { existsSync } from 'node:fs';

const dirs = ['cmd', 'internal'].filter((d) => existsSync(d));
if (dirs.length === 0) process.exit(0);
const out = execFileSync('gofmt', ['-l', ...dirs], { encoding: 'utf8' }).trim();
if (out) {
  console.error(`not gofmt-formatted (run gofmt -w on them):\n${out}`);
  process.exit(1);
}
