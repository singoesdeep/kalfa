// A scripted stand-in for the claude and codex CLIs, used by the end-to-end
// parity suite (scripts/e2e-parity.mjs and internal/e2e). See
// testdata/parity/README.md, "e2e/".
//
// Usage: node fake-provider.cjs <provider> [args...]
//
// Reads stdin to the end, records the call as one line in
// $KALFA_E2E_DIR/calls-<provider>.log, then answers with the Nth entry of the
// JSON array in $KALFA_E2E_DIR/<provider>.json, N being the number of calls
// recorded before this one. An entry is {stdout, stderr, exitCode, write}:
// `write` maps paths relative to the working directory to file contents.
'use strict';
const fs = require('node:fs');
const path = require('node:path');

const provider = process.argv[2];
const dir = process.env.KALFA_E2E_DIR;
if (!provider || !dir) {
  process.stderr.write('fake-provider: needs a provider argument and KALFA_E2E_DIR\n');
  process.exit(127);
}

const chunks = [];
process.stdin.on('data', (chunk) => chunks.push(chunk));
process.stdin.on('error', () => {});
process.stdin.on('end', answer);
process.stdin.resume();

function answer() {
  const log = path.join(dir, `calls-${provider}.log`);
  const previous = fs.existsSync(log)
    ? fs.readFileSync(log, 'utf8').split('\n').filter((line) => line !== '').length
    : 0;
  fs.appendFileSync(log, `${previous + 1}\n`);

  const responses = JSON.parse(fs.readFileSync(path.join(dir, `${provider}.json`), 'utf8'));
  const entry = responses[previous];
  if (!entry) {
    process.stderr.write(`fake-provider: no scripted response for ${provider} call ${previous + 1}\n`);
    process.exit(1);
  }
  for (const [rel, content] of Object.entries(entry.write ?? {})) {
    const target = path.join(process.cwd(), rel);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, content);
  }
  process.stdout.write(entry.stdout ?? '', () => {
    process.stderr.write(entry.stderr ?? '', () => process.exit(entry.exitCode ?? 0));
  });
}
