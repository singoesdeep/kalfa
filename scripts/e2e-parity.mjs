// Generate the end-to-end parity goldens under testdata/parity/e2e/.
//
// Run with `node --import tsx scripts/e2e-parity.mjs [name...]`; names limit
// the run to those scenarios (ADR 0284). Every scenario in
// testdata/parity/e2e/<name>/scenario.json runs through the TypeScript CLI,
// `node --import tsx src/cli/main.ts`, which is the source dist/cli/main.js is
// built from, with no build step. What it printed, the files it left and the
// branches it made are normalised and written to expected.json next to the
// scenario. internal/e2e runs the same scenarios through the Go binary and
// compares against these files. See testdata/parity/README.md, "e2e/", and
// ADR 0283.
//
// The scenario setup and the normalisation here have a Go twin in
// internal/e2e; a change to one is a change to both.
import { spawnSync } from 'node:child_process';
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const REPO = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const E2E = join(REPO, 'testdata', 'parity', 'e2e');
const FAKE_PROVIDER = join(E2E, 'fake-provider.cjs');
const MAIN = join(REPO, 'src', 'cli', 'main.ts');
const TSX = import.meta.resolve('tsx');
const WINDOWS = process.platform === 'win32';
const FIXED_DATE = '2026-01-01T00:00:00Z';

// ---------------------------------------------------------------------------
// Normalisation. internal/e2e/normalize.go implements the same rules in the
// same order.

const TIME_RE = /\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})?/g;
const RUN_ID_RE = /\b\d{8}-\d{6}\b/g;
const PATH_TAIL_RE = /(<REPO>|<TMP>)((?:(?:\\\\|\\|\/)[\w.\-~@+]+)+)/g;
const DURATION_RE = /\b\d+\.\ds\b/g;
const DURATION_JSON_RE = /("durationMs":\s*)\d+/g;
const PID_JSON_RE = /("pid":\s*)\d+/g;
const SHA_RE = /\b(?:[0-9a-f]{40}|[0-9a-f]{7,12})\b/g;

/**
 * Every spelling of `path` a program may print: as given, with either
 * separator, JSON-escaped, and each of those lower-cased (`kalfa gc` prints
 * its roots lower-cased on Windows, where it compares paths that way).
 */
function pathForms(path) {
  const forms = new Set([path, path.replaceAll('\\', '/'), path.replaceAll('/', '\\')]);
  for (const form of [...forms]) {
    if (form.includes('\\')) forms.add(form.replaceAll('\\', '\\\\'));
  }
  for (const form of [...forms]) forms.add(form.toLowerCase());
  return [...forms];
}

/**
 * Normalise `text` for comparison. `paths.repo` and `paths.tmp` list every
 * known spelling of the scenario repository and of the other temp
 * directories; each becomes `<REPO>` or `<TMP>`, the longest first.
 */
export function normalize(text, paths) {
  let out = text.replaceAll('\r\n', '\n');
  const pairs = [];
  for (const p of paths.repo) for (const form of pathForms(p)) pairs.push([form, '<REPO>']);
  for (const p of paths.tmp) for (const form of pathForms(p)) pairs.push([form, '<TMP>']);
  pairs.sort((a, b) => b[0].length - a[0].length || (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));
  for (const [from, to] of pairs) {
    if (from !== '') out = out.replaceAll(from, to);
  }
  // A path below a placeholder is written with `/`, so goldens are the same
  // on every platform: `<REPO>\kalfa.yaml` and `<REPO>\\kalfa.yaml` (JSON)
  // become `<REPO>/kalfa.yaml`.
  out = out.replace(PATH_TAIL_RE, (_, head, tail) => head + tail.replaceAll('\\\\', '/').replaceAll('\\', '/'));
  out = out.replace(TIME_RE, '<TIME>');
  out = out.replace(RUN_ID_RE, '<RUN_ID>');
  out = out.replace(DURATION_RE, '<DURATION>');
  out = out.replace(DURATION_JSON_RE, '$1<DURATION>');
  out = out.replace(PID_JSON_RE, '$1<PID>');
  out = out.replace(SHA_RE, '<SHA>');
  return out;
}

/**
 * Whether a collected file is compared as a JSON value rather than as text:
 * run state under `.kalfa/`. A record the Go port creates is written in
 * schema key order, the TypeScript's in insertion order (ADR 0188), so these
 * files are compared with their keys sorted.
 */
export function comparedAsJsonValue(rel) {
  return rel.startsWith('.kalfa/') && rel.endsWith('.json');
}

function sortKeys(value) {
  if (Array.isArray(value)) return value.map(sortKeys);
  if (value !== null && typeof value === 'object') {
    return Object.fromEntries(Object.keys(value).sort().map((key) => [key, sortKeys(value[key])]));
  }
  return value;
}

/** `text` parsed and written again with every object's keys sorted, indented by two spaces. */
export function canonicalJson(text) {
  return JSON.stringify(sortKeys(JSON.parse(text)), null, 2);
}

// ---------------------------------------------------------------------------
// Scenario setup. internal/e2e/e2e_test.go does the same.

/** The directory holding `name` on the current PATH. */
function whichDir(name) {
  const exts = WINDOWS ? ['.exe', '.cmd', '.bat', ''] : [''];
  for (const dir of (process.env.PATH ?? '').split(delimiter)) {
    if (!dir) continue;
    for (const ext of exts) {
      const candidate = join(dir, name + ext);
      try {
        if (statSync(candidate).isFile()) return dir;
      } catch {
        // not here
      }
    }
  }
  throw new Error(`${name} is not on PATH`);
}

/** The 8.3 short form of a Windows path, or undefined. */
function shortPath(path) {
  if (!WINDOWS) return undefined;
  const run = spawnSync(process.env.ComSpec ?? 'cmd.exe', ['/d', '/c', `for %I in ("${path}") do @echo %~sI`], {
    encoding: 'utf8',
    windowsVerbatimArguments: true,
  });
  const out = (run.stdout ?? '').trim();
  return out === '' ? undefined : out;
}

/** Every spelling of a directory: as given, its real path, and its short form. */
function spellings(path) {
  const all = new Set([path]);
  try {
    all.add(realpathSync(path));
    all.add(realpathSync.native(path));
  } catch {
    // gone already
  }
  for (const p of [...all]) {
    const short = shortPath(p);
    if (short) all.add(short);
  }
  return [...all];
}

function writeFiles(root, files) {
  for (const [rel, content] of Object.entries(files)) {
    const target = join(root, ...rel.split('/'));
    mkdirSync(dirname(target), { recursive: true });
    writeFileSync(target, content);
  }
}

function makeShim(bin, provider) {
  if (WINDOWS) {
    writeFileSync(join(bin, `${provider}.cmd`), `@"${process.execPath}" "${FAKE_PROVIDER}" ${provider} %*\r\n`);
  } else {
    const shim = join(bin, provider);
    writeFileSync(shim, `#!/bin/sh\nexec "${process.execPath}" "${FAKE_PROVIDER}" ${provider} "$@"\n`);
    chmodSync(shim, 0o755);
  }
}

function scenarioEnv(root, bin, e2eDir) {
  const home = join(root, 'home');
  mkdirSync(home, { recursive: true });
  const gitconfig = join(root, 'gitconfig');
  writeFileSync(
    gitconfig,
    '[user]\n\tname = Kalfa E2E\n\temail = e2e@example.com\n[commit]\n\tgpgsign = false\n[init]\n\tdefaultBranch = main\n',
  );
  const pathDirs = [bin, whichDir('git'), dirname(process.execPath)];
  const env = {};
  if (WINDOWS) {
    const systemRoot = process.env.SystemRoot ?? 'C:\\Windows';
    pathDirs.push(join(systemRoot, 'System32'));
    env.SystemRoot = systemRoot;
    for (const key of ['ComSpec', 'PATHEXT', 'TEMP', 'TMP']) {
      if (process.env[key] !== undefined) env[key] = process.env[key];
    }
  }
  Object.assign(env, {
    PATH: [...new Set(pathDirs)].join(delimiter),
    HOME: home,
    USERPROFILE: home,
    GIT_CONFIG_GLOBAL: gitconfig,
    GIT_CONFIG_NOSYSTEM: '1',
    GIT_AUTHOR_DATE: FIXED_DATE,
    GIT_COMMITTER_DATE: FIXED_DATE,
    TZ: 'UTC',
    NO_COLOR: '1',
    KALFA_E2E_DIR: e2eDir,
  });
  return env;
}

function git(repo, env, args) {
  const run = spawnSync('git', args, { cwd: repo, env, encoding: 'utf8' });
  if (run.status !== 0) throw new Error(`git ${args.join(' ')}: ${run.stderr}${run.error ?? ''}`);
  return run.stdout;
}

/** Block for `ms` milliseconds: a second run must not get the first one's id. */
function sleep(ms) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}

/** The `runId` of `.kalfa/state.json`, which a step's `<RUN_ID>` argument stands for. */
function currentRunId(name, repo) {
  const file = join(repo, '.kalfa', 'state.json');
  const runId = existsSync(file) ? JSON.parse(readFileSync(file, 'utf8')).runId : undefined;
  if (typeof runId !== 'string') throw new Error(`${name}: <RUN_ID> in a step, but .kalfa/state.json has no runId`);
  return runId;
}

// ---------------------------------------------------------------------------

function runScenario(name) {
  const dir = join(E2E, name);
  const scenario = JSON.parse(readFileSync(join(dir, 'scenario.json'), 'utf8'));
  const root = mkdtempSync(join(tmpdir(), 'kalfa-e2e-'));
  try {
    const repo = join(root, 'repo');
    const bin = join(root, 'bin');
    const e2eDir = join(root, 'e2e');
    for (const d of [repo, bin, e2eDir]) mkdirSync(d, { recursive: true });
    const providers = Object.keys(scenario.providers ?? {}).sort();
    for (const provider of providers) {
      writeFileSync(join(e2eDir, `${provider}.json`), JSON.stringify(scenario.providers[provider]));
      makeShim(bin, provider);
    }
    const env = scenarioEnv(root, bin, e2eDir);

    // `"git": false` leaves the repository directory a plain directory.
    const gitRepo = scenario.git !== false;
    if (gitRepo) git(repo, env, ['init', '-q']);
    writeFiles(repo, scenario.files ?? {});
    if (gitRepo && scenario.commit) {
      git(repo, env, ['add', '-A']);
      git(repo, env, ['commit', '-q', '--allow-empty', '-m', 'initial']);
    }

    const paths = { repo: spellings(repo), tmp: [...spellings(root), ...spellings(tmpdir())] };
    const norm = (text) => normalize(text, paths);

    const steps = [];
    for (const step of scenario.steps) {
      // A step without args is setup between invocations, and is not
      // recorded: it sleeps, writes files, then commits them.
      if (step.args === undefined) {
        if (step.sleepMs) sleep(step.sleepMs);
        writeFiles(repo, step.write ?? {});
        if (step.commit !== undefined) {
          git(repo, env, ['add', '-A']);
          git(repo, env, ['commit', '-q', '-m', step.commit]);
        }
        continue;
      }
      const args = step.args.map((arg) => (arg.includes('<RUN_ID>') ? arg.replaceAll('<RUN_ID>', currentRunId(name, repo)) : arg));
      const run = spawnSync(process.execPath, ['--import', TSX, MAIN, ...args], {
        cwd: repo,
        env,
        input: step.stdin ?? '',
        encoding: 'utf8',
        timeout: 120_000,
      });
      if (run.error || run.status === null) {
        throw new Error(`${name}: kalfa ${step.args.join(' ')}: ${run.error ?? `killed by ${run.signal}`}`);
      }
      steps.push({ args: step.args, stdout: norm(run.stdout), stderr: norm(run.stderr), exitCode: run.status });
    }

    const runsDir = join(repo, '.kalfa', 'runs');
    const runIds = existsSync(runsDir)
      ? readdirSync(runsDir).filter((id) => statSync(join(runsDir, id)).isDirectory()).sort()
      : [];
    const files = {};
    for (const rel of scenario.collect?.files ?? []) {
      if (rel.includes('<RUN_ID>') && runIds.length > 1) {
        throw new Error(`${name}: ${rel} is ambiguous, there is more than one run: ${runIds.join(', ')}`);
      }
      const resolved = rel.includes('<RUN_ID>') ? (runIds[0] ? rel.replaceAll('<RUN_ID>', runIds[0]) : undefined) : rel;
      const target = resolved === undefined ? undefined : join(repo, ...resolved.split('/'));
      if (target === undefined || !existsSync(target)) throw new Error(`${name}: ${rel} was not written`);
      const text = readFileSync(target, 'utf8');
      files[rel] = norm(comparedAsJsonValue(rel) ? canonicalJson(text) : text);
    }

    const branches = [];
    if (scenario.collect?.branches) {
      const names = git(repo, env, ['for-each-ref', '--format=%(refname:short)', 'refs/heads'])
        .split('\n')
        .filter((line) => line !== '')
        .sort();
      for (const branch of names) {
        const subjects = git(repo, env, ['log', '--format=%s', branch, '--'])
          .split('\n')
          .filter((line) => line !== '')
          .map(norm);
        branches.push({ name: norm(branch), subjects });
      }
    }

    const providerCalls = {};
    for (const provider of providers) {
      const log = join(e2eDir, `calls-${provider}.log`);
      providerCalls[provider] = existsSync(log)
        ? readFileSync(log, 'utf8').split('\n').filter((line) => line !== '').length
        : 0;
    }

    const golden = `${JSON.stringify({ steps, files, branches, providerCalls }, null, 2)}\n`;
    for (const leak of [...paths.repo, ...paths.tmp].flatMap(pathForms)) {
      if (leak.length > 3 && golden.includes(leak)) throw new Error(`${name}: golden still contains ${leak}`);
    }
    writeFileSync(join(dir, 'expected.json'), golden);
  } finally {
    rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  }
}

// The normaliser's own vectors: internal/e2e checks its Go twin against them.
function normalizeCases() {
  const cases = JSON.parse(readFileSync(join(E2E, 'normalize-cases.json'), 'utf8'));
  const out = cases.map((c) => ({
    name: c.name,
    output: normalize(c.json ? canonicalJson(c.input) : c.input, c.paths),
  }));
  writeFileSync(join(E2E, 'normalize-expected.json'), `${JSON.stringify(out, null, 2)}\n`);
}

normalizeCases();
const scenarios = readdirSync(E2E)
  .filter((name) => existsSync(join(E2E, name, 'scenario.json')))
  // Names on the command line regenerate only those scenarios.
  .filter((name) => process.argv.length <= 2 || process.argv.slice(2).includes(name))
  .sort();
for (const name of scenarios) runScenario(name);
console.log(`e2e scenarios: ${scenarios.length}`);
