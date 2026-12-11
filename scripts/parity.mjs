// Generate the TypeScript golden outputs under testdata/parity/.
//
// Run with `npm run parity` (tsx), which lets this module import the
// TypeScript sources directly. The Go port loads the same inputs and compares
// its output with the goldens written here; see testdata/parity/README.md.
//
// Deterministic by construction: directory listings are sorted, nothing here
// reads the clock, and every absolute path the code under test reports for an
// input file is replaced as a whole by the literal `<PATH>`. A golden that
// still contains a machine path after that is an error, not a golden.
import { spawnSync } from 'node:child_process';
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { ConfigError, loadConfig, loadPlan } from '../src/config/load.ts';
import { PlanSchema, TaskSchema, topoOrder } from '../src/plan/schema.ts';
import { renderBoard, renderBoardPlain } from '../src/board/board.ts';
import { formatDepWarnings } from '../src/plan/deps.ts';
import { readStateFile } from '../src/state/schema.ts';
import { StateStore } from '../src/state/store.ts';
import { recordCostUsd } from '../src/state/chain.ts';
import { describe } from '../src/cli/watch.ts';
import { AUTONOMY_CONTRACT, REVIEW_OUTPUT_SCHEMA, retryPrompt, reviewPrompt, taskPrompt } from '../src/prompts/contract.ts';
import { blockingFindings, formatFindings, parseReviewPayload } from '../src/review/review.ts';
import { checkFindings, formatDiscarded, normalizeClaimPath } from '../src/review/claims.ts';
import { detectNonConvergence, sameFinding } from '../src/review/convergence.ts';
import {
  CodexUsage,
  claudeArgs,
  codexArgs,
  codexMessageFromJsonl,
  codexOutcome,
  denySettings,
  describeAbort,
  estimateCostUsd,
  formatBudget,
  parseClaudeResult,
  parseClaudeStream,
  priceFor,
  quoteForCmd,
  toolEventsFromLine,
} from '../src/agents/provider.ts';
import { classifyProviderFailure, codexProviderFailure, providerResetAt } from '../src/agents/provider-failure.ts';
import { AgentSchema, ConfigSchema, DEFAULT_DENY_COMMANDS } from '../src/config/schema.ts';
import { interviewPrompt, planPrompt } from '../src/plan/generate.ts';
import { specPrompt } from '../src/spec/spec.ts';
import { formatBytes } from '../src/gc/gc.ts';
import { ADR_DIR, adrInstructions, applyAdrRenumbering, citesAdr, parseAdr, renderAdrIndex } from '../src/adr/adr.ts';
import { buildFollowupPlan, renderFindingsDoc, renderTrend, sourceArea } from '../src/followup/followup.ts';
import { writeReport } from '../src/auto/report.ts';
import { autoDir } from '../src/auto/state.ts';
import { renderReport } from '../src/doctor/render.ts';
import { buildProgram } from '../src/cli/program.ts';
import { createRenderer } from '../src/cli/render.ts';
import { AGENT_SKILL, EXAMPLE_PLAN, exampleConfig } from '../src/config/templates.ts';
import { CommanderError } from 'commander';

const REPO = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const PARITY = join(REPO, 'testdata', 'parity');
const PLACEHOLDER = '<PATH>';
const YAML_ERROR = ' is not valid YAML: ';

/** Subdirectories of `dir`, sorted by name. */
function caseDirs(dir) {
  return readdirSync(dir)
    .filter((name) => statSync(join(dir, name)).isDirectory())
    .sort();
}

/** Replace each absolute path, longest first, with `<PATH>`. */
function scrub(text, paths) {
  let out = text;
  for (const path of [...paths].sort((a, b) => b.length - a.length)) {
    out = out.split(path).join(PLACEHOLDER);
  }
  return out;
}

/**
 * scrub for JSON text: each path as JSON writes it inside a string, where a
 * Windows backslash is doubled, so the raw spelling would never match.
 */
function scrubJson(text, paths) {
  return scrub(text, paths.map((path) => JSON.stringify(path).slice(1, -1)));
}

/** Refuse to write a golden that still names this machine. */
function assertClean(text, where, extra = []) {
  for (const path of [REPO, ...extra]) {
    if (text.includes(path) || text.includes(path.replace(/\\/g, '\\\\'))) {
      throw new Error(`${where}: golden still contains the absolute path ${path}`);
    }
  }
}

function writeGolden(path, text, extra = []) {
  assertClean(text, path, extra);
  writeFileSync(path, text, 'utf8');
}

const json = (value) => `${JSON.stringify(value, null, 2)}\n`;

function counted(kind, n) {
  process.stdout.write(`parity: ${n} ${kind}\n`);
}

// (a) config: loadConfig(caseDir)
function configCases() {
  const root = join(PARITY, 'config');
  const cases = caseDirs(root);
  for (const name of cases) {
    const dir = join(root, name);
    let result;
    try {
      const { config } = loadConfig(dir);
      result = { ok: true, config };
    } catch (err) {
      if (!(err instanceof ConfigError)) throw err;
      const message = scrub(err.message, [err.path]);
      const at = message.indexOf(YAML_ERROR);
      // The parser's own text is exempt from byte parity (ADR 0158).
      result = at >= 0
        ? { ok: false, errorPrefix: message.slice(0, at + YAML_ERROR.length) }
        : { ok: false, error: message };
    }
    writeGolden(join(dir, 'expected.json'), json(result), [dir]);
  }
  counted('config cases', cases.length);
}

// (b) plan: loadPlan, topoOrder, formatDepWarnings
function planCases() {
  const root = join(PARITY, 'plan');
  const cases = caseDirs(root);
  for (const name of cases) {
    const dir = join(root, name);
    let result;
    try {
      const { plan } = loadPlan(dir, 'kalfa.plan.json');
      result = {
        ok: true,
        plan,
        order: topoOrder(plan).map((task) => task.id),
        depWarnings: formatDepWarnings(plan),
      };
    } catch (err) {
      if (!(err instanceof ConfigError)) throw err;
      result = { ok: false, error: scrub(err.message, [err.path]) };
    }
    writeGolden(join(dir, 'expected.json'), json(result), [dir]);
  }
  counted('plan cases', cases.length);
}

// (c) validate: the CLI's stdout, run from the case directory
function validateCases() {
  const root = join(PARITY, 'validate');
  const main = join(REPO, 'src', 'cli', 'main.ts');
  const cases = caseDirs(root);
  for (const name of cases) {
    const dir = join(root, name);
    const run = spawnSync(
      process.execPath,
      ['--import', 'tsx', main, 'validate', '-c', 'kalfa.yaml', '-p', 'kalfa.plan.json'],
      { cwd: dir, encoding: 'utf8', env: { ...process.env, NO_COLOR: '1' } },
    );
    if (run.status !== 0) {
      throw new Error(`validate ${name} exited ${run.status}:\n${run.stderr}${run.error ?? ''}`);
    }
    const out = scrub(run.stdout, [resolve(dir, 'kalfa.yaml'), resolve(dir, 'kalfa.plan.json')]);
    writeGolden(join(dir, 'expected.txt'), out, [dir]);
  }
  counted('validate cases', cases.length);
}

// (d) state: readStateFile, then a StateStore load + save in a temp directory
function stateCases() {
  const root = join(PARITY, 'state');
  const inputs = readdirSync(root)
    .filter((name) => name.endsWith('.state.json'))
    .sort();
  for (const file of inputs) {
    const input = join(root, file);
    const loaded = readStateFile(input);
    if (!loaded) throw new Error(`${input}: no state read`);

    const tmp = mkdtempSync(join(tmpdir(), 'kalfa-parity-'));
    try {
      mkdirSync(join(tmp, '.kalfa'), { recursive: true });
      const statePath = join(tmp, '.kalfa', 'state.json');
      copyFileSync(input, statePath);
      // The record's own run id, so the store loads it instead of starting fresh.
      const store = new StateStore(tmp, loaded.record.runId, loaded.record.planPath);
      if (store.run.runId !== loaded.record.runId || store.run.startedAt !== loaded.record.startedAt) {
        throw new Error(`${input}: StateStore did not load the record`);
      }
      // A no-op update: the store's one way to write its record back.
      store.setRunMeta({});
      const rewritten = scrubJson(readFileSync(statePath, 'utf8'), [tmp]);
      const golden = {
        loaded: JSON.parse(scrubJson(JSON.stringify(loaded), [input])),
        rewritten,
        costUsd: recordCostUsd(loaded.record),
      };
      writeGolden(join(root, file.replace(/\.state\.json$/, '.expected.json')), json(golden), [tmp]);
    } finally {
      rmSync(tmp, { recursive: true, force: true });
    }
  }
  counted('state files', inputs.length);
}

// (e) journal: describe(event) for every line
function journalCases() {
  const root = join(PARITY, 'journal');
  const events = readFileSync(join(root, 'events.jsonl'), 'utf8')
    .split('\n')
    .filter((line) => line.trim() !== '')
    .map((line) => JSON.parse(line));

  // Every event type describe() handles must be covered by the input.
  const watch = readFileSync(join(REPO, 'src', 'cli', 'watch.ts'), 'utf8');
  const body = watch.slice(watch.indexOf('export function describe('));
  const handled = [...body.matchAll(/case '([a-z_]+)':/g)].map((m) => m[1]);
  const seen = new Set(events.map((event) => event.type));
  const missing = handled.filter((type) => !seen.has(type));
  if (missing.length > 0) throw new Error(`events.jsonl has no event for: ${missing.join(', ')}`);

  const lines = events.map((event, index) => ({ index, line: describe(event) ?? null }));
  writeGolden(join(root, 'describe.expected.json'), json(lines));
  counted('journal events', events.length);
}

// (f) prompts: taskPrompt, retryPrompt and reviewPrompt for each case, plus
// the autonomy contract and the review output schema. An argument a case
// leaves out is passed as undefined, so the TypeScript default applies.
function prompts() {
  const root = join(PARITY, 'prompts');
  const cases = JSON.parse(readFileSync(join(root, 'cases.json'), 'utf8'))
    .slice()
    .sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  const seen = new Set();
  for (const { name, fn, args } of cases) {
    if (seen.has(name)) throw new Error(`prompts/cases.json: duplicate case ${name}`);
    seen.add(name);
    const task = TaskSchema.parse(args.task);
    let prompt;
    switch (fn) {
      case 'task':
        prompt = taskPrompt(task, args.gateCommands, args.completed, args.adrInstructions);
        break;
      case 'retry':
        prompt = retryPrompt(
          task,
          args.attempt,
          args.feedback,
          args.prior,
          args.gateCommands,
          args.adrInstructions,
        );
        break;
      case 'review':
        prompt = reviewPrompt(task, args.gateCommands, args.protectedCallout, args.upcoming, args.diff);
        break;
      default:
        throw new Error(`prompts/cases.json: ${name} has unknown fn ${fn}`);
    }
    writeGolden(join(root, `${name}.expected.txt`), prompt);
  }
  writeGolden(join(root, 'autonomy-contract.expected.txt'), AUTONOMY_CONTRACT);
  writeGolden(join(root, 'review-output-schema.expected.json'), JSON.stringify(REVIEW_OUTPUT_SCHEMA));
  counted('prompt cases', cases.length);
}

// (g) review: parseReviewPayload, formatFindings, blockingFindings at every
// threshold, normalizeClaimPath, checkFindings with formatDiscarded,
// sameFinding and detectNonConvergence. undefined is written as null.
function review() {
  const root = join(PARITY, 'review');
  const cases = JSON.parse(readFileSync(join(root, 'cases.json'), 'utf8'));
  const golden = {
    parseReviewPayload: cases.parseReviewPayload.map(({ name, text }) => ({
      name,
      findings: parseReviewPayload(text) ?? null,
    })),
    formatFindings: cases.formatFindings.map(({ name, findings }) => ({ name, text: formatFindings(findings) })),
    blockingFindings: cases.blockingFindings.map(({ name, findings }) => ({
      name,
      minor: blockingFindings(findings, 'minor'),
      major: blockingFindings(findings, 'major'),
      blocker: blockingFindings(findings, 'blocker'),
    })),
    normalizeClaimPath: cases.normalizeClaimPath.map((input) => ({ input, output: normalizeClaimPath(input) })),
    checkFindings: cases.checkFindings.map(({ name, findings, changedFiles }) => {
      const checked = checkFindings(findings, changedFiles);
      return { name, checked, discardedLines: formatDiscarded(checked.discarded) };
    }),
    sameFinding: cases.sameFinding.map(({ name, a, b }) => ({ name, same: sameFinding(a, b) })),
    detectNonConvergence: cases.detectNonConvergence.map(({ name, rounds }) => ({
      name,
      result: detectNonConvergence(rounds) ?? null,
    })),
  };
  writeGolden(join(root, 'expected.json'), json(golden));
  const n = Object.values(cases).reduce((sum, list) => sum + list.length, 0);
  counted('review cases', n);
}

// (h) agents: argument building, cmd quoting, budgets, deny settings, claude
// transcript parsing, tool events, codex usage and price estimates, codex
// messages and outcomes, provider failure classification, reset hints and
// abort descriptions. Every case has a name; each section is sorted by it.
// Each result has a fixed shape, with an absent optional written as null
// (ADR 0186).
const AGENTS_NOW = Date.parse('2026-12-05T16:00:00Z');

function agents() {
  const root = join(PARITY, 'agents');
  const transcripts = join(root, 'transcripts');
  const cases = JSON.parse(readFileSync(join(root, 'cases.json'), 'utf8'));
  const transcript = (file) => readFileSync(join(transcripts, file), 'utf8');
  // A raw agent goes through AgentSchema; a whole config through ConfigSchema,
  // so the reviewer gets its read-only defaults.
  const agentOf = (c) => (c.config ? ConfigSchema.parse(c.config).agents.reviewer : AgentSchema.parse(c.agent));
  const orNull = (value) => (value === undefined ? null : value);
  const claudeResult = (r) => ({
    text: r.text,
    costUsd: r.costUsd,
    sessionId: orNull(r.sessionId),
    subtype: r.subtype,
    aborted: r.aborted,
    providerFailure: orNull(r.providerFailure),
    budgetExceeded: orNull(r.budgetExceeded),
  });
  const resetAt = (message) => {
    const at = providerResetAt(message, AGENTS_NOW);
    if (at === undefined) return null;
    if (Number.isNaN(at)) throw new Error(`providerResetAt(${JSON.stringify(message)}) is NaN`);
    return new Date(at).toISOString();
  };

  const run = {
    claudeArgs: (c) => {
      const extras = c.extras ?? {};
      const args = claudeArgs(agentOf(c), extras);
      return { args, quoted: args.map(quoteForCmd) };
    },
    codexArgs: (c) => ({ args: codexArgs(agentOf(c), c.schemaPath) }),
    quoteForCmd: (c) => ({ input: c.input, output: quoteForCmd(c.input) }),
    formatBudget: (c) => ({ usd: c.usd, output: formatBudget(c.usd) }),
    denySettings: (c) => ({ settings: denySettings(c.commands ?? DEFAULT_DENY_COMMANDS) }),
    claudeTranscripts: (c) => {
      const stdout = transcript(c.transcript);
      return { stream: claudeResult(parseClaudeStream(stdout)), result: claudeResult(parseClaudeResult(stdout)) };
    },
    // `at` reads the clock, so it is left out.
    toolEventsFromLine: (c) => ({
      events: toolEventsFromLine(c.line).map(({ name, detail }) => ({ name, detail: orNull(detail) })),
    }),
    codexUsage: (c) => {
      const usage = new CodexUsage();
      for (const line of transcript(c.transcript).split('\n')) usage.add(line);
      const total = usage.total();
      const price = priceFor(c.agent, c.pricing);
      return {
        seen: usage.seen,
        total,
        price: orNull(price),
        costUsd: price ? estimateCostUsd(total, price) : null,
      };
    },
    codexMessageFromJsonl: (c) => ({ message: orNull(codexMessageFromJsonl(transcript(c.transcript))) }),
    codexOutcome: (c) => {
      const r = codexOutcome(c.input);
      return {
        result: {
          text: r.text,
          ok: r.ok,
          lingered: r.lingered,
          budgetExceeded: orNull(r.budgetExceeded),
          note: orNull(r.note),
          error: orNull(r.error),
        },
      };
    },
    classifyProviderFailure: (c) => ({ failure: orNull(classifyProviderFailure(...c.messages)) }),
    codexProviderFailure: (c) => ({ failure: orNull(codexProviderFailure(c.stdout, c.stderr)) }),
    providerResetAt: (c) => ({ message: c.message, resetAt: resetAt(c.message) }),
    describeAbort: (c) => ({ subtype: c.subtype, text: describeAbort(c.subtype) }),
  };

  const sections = Object.keys(cases).sort();
  const unknown = sections.filter((key) => !(key in run));
  const missing = Object.keys(run).filter((key) => !(key in cases));
  if (unknown.length > 0 || missing.length > 0) {
    throw new Error(`agents/cases.json: unknown sections [${unknown}], missing sections [${missing}]`);
  }
  const golden = {};
  let n = 0;
  for (const section of sections) {
    const list = cases[section]
      .slice()
      .sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
    const seen = new Set();
    golden[section] = list.map((c) => {
      if (typeof c.name !== 'string' || c.name === '') throw new Error(`agents/cases.json: ${section} has a case without a name`);
      if (seen.has(c.name)) throw new Error(`agents/cases.json: duplicate ${section} case ${c.name}`);
      seen.add(c.name);
      return { name: c.name, ...run[section](c) };
    });
    n += list.length;
  }
  writeGolden(join(root, 'expected.json'), json(golden));
  counted('agents cases', n);
}

// (i) adr: parseAdr, renderAdrIndex, adrInstructions, applyAdrRenumbering and
// citesAdr. undefined is written as null. adrInstructions names ADR_DIR, which
// is `docs\adr` on Windows, so every ADR_DIR in its text is written as
// `docs/adr` and the golden is the same on both platforms (ADR 0208).
function adr() {
  const root = join(PARITY, 'adr');
  const cases = JSON.parse(readFileSync(join(root, 'cases.json'), 'utf8'));
  const golden = {
    parseAdr: cases.parseAdr.map(({ name, fileName, content }) => ({
      name,
      entry: parseAdr(fileName, content) ?? null,
    })),
    renderAdrIndex: cases.renderAdrIndex.map(({ name, entries }) => ({ name, text: renderAdrIndex(entries) })),
    adrInstructions: cases.adrInstructions.map(({ name, next, taskId }) => ({
      name,
      text: adrInstructions(next, taskId).split(ADR_DIR).join('docs/adr'),
    })),
    applyAdrRenumbering: cases.applyAdrRenumbering.map(({ name, text, mapping }) => ({
      name,
      text: applyAdrRenumbering(text, mapping),
    })),
    citesAdr: cases.citesAdr.map(({ name, text, num }) => ({ name, cites: citesAdr(text, num) })),
  };
  writeGolden(join(root, 'expected.json'), json(golden));
  const n = Object.values(cases).reduce((sum, list) => sum + list.length, 0);
  counted('adr cases', n);
}

// (j) board: renderBoard and renderBoardPlain over a parsed plan and state
function boardCases() {
  const root = join(PARITY, 'board');
  const cases = caseDirs(root);
  for (const name of cases) {
    const dir = join(root, name);
    const plan = PlanSchema.parse(JSON.parse(readFileSync(join(dir, 'plan.json'), 'utf8')));
    const loaded = readStateFile(join(dir, 'state.json'));
    if (!loaded) throw new Error(`board ${name}: no state read`);
    const run = loaded.record;
    const golden = {
      board: renderBoard(plan, run),
      plain: renderBoardPlain(plan, run),
      plainInterrupted: renderBoardPlain(plan, run, { interrupted: true }),
    };
    writeGolden(join(dir, 'expected.json'), json(golden), [dir]);
  }
  counted('board cases', cases.length);
}

// (k) generate: interviewPrompt, planPrompt and specPrompt for each case. An argument a
// case leaves out is passed as undefined, so the TypeScript default applies.
function generate() {
  const root = join(PARITY, 'generate');
  const cases = JSON.parse(readFileSync(join(root, 'cases.json'), 'utf8'))
    .slice()
    .sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  const seen = new Set();
  for (const { name, fn, args } of cases) {
    if (seen.has(name)) throw new Error(`generate/cases.json: duplicate case ${name}`);
    seen.add(name);
    let prompt;
    switch (fn) {
      case 'interview':
        prompt = interviewPrompt(args.goal, args.maxQuestions);
        break;
      case 'plan':
        prompt = planPrompt(args.goal, args.answers, args.repair, args.spec);
        break;
      case 'spec':
        prompt = specPrompt(args.goal, args.answers, args.repair);
        break;
      default:
        throw new Error(`generate/cases.json: ${name} has unknown fn ${fn}`);
    }
    writeGolden(join(root, `${name}.expected.txt`), prompt);
  }
  counted('generate cases', cases.length);
}

// (l) gc: formatBytes over fixed sizes, B through the TB cap.
function gc() {
  const root = join(PARITY, 'gc');
  mkdirSync(root, { recursive: true });
  const sizes = [0, 1, 1023, 1024, 1536, 1048576, 5905580032, 3298534883328, 1125899906842624];
  const golden = sizes.map((bytes) => ({ bytes, text: formatBytes(bytes) }));
  writeGolden(join(root, 'format-bytes.json'), json(golden));
  counted('gc formatBytes cases', sizes.length);
}

// (m) followup: buildFollowupPlan and renderFindingsDoc for each ledger-entry
// case, renderTrend over a fixed trend (a null cost is passed as undefined,
// the unknown cost), and a sourceArea table (a null input is undefined).
function followupCases() {
  const root = join(PARITY, 'followup');
  const cases = JSON.parse(readFileSync(join(root, 'cases.json'), 'utf8'));
  for (const { name, runId, round, open, ledger, maxFindingsPerTask } of cases.plans) {
    const plan = buildFollowupPlan(runId, round, open, ledger, maxFindingsPerTask);
    const planPath = join(root, `${name}.plan.json`);
    if (plan === undefined) rmSync(planPath, { force: true });
    else writeGolden(planPath, JSON.stringify(plan, null, 2));
    writeGolden(join(root, `${name}.findings.md`), renderFindingsDoc(runId, round, open));
  }
  const trend = cases.trend.map((t) => ({ ...t, costUsd: t.costUsd ?? undefined }));
  writeGolden(join(root, 'trend.txt'), renderTrend(trend));
  const areas = cases.sourceArea.map((input) => ({ input, area: sourceArea(input ?? undefined) }));
  writeGolden(join(root, 'sourceArea.json'), json(areas));
  counted('followup cases', cases.plans.length + 1 + cases.sourceArea.length);
}

// (n) auto: writeReport in a temp dir over the fixed chain.json, once for
// each case of cases.json (one per EndReason; a missing finalBranch or detail
// is left out of the summary), saving the REPORT.md text.
function autoCases() {
  const root = join(PARITY, 'auto');
  const chain = JSON.parse(readFileSync(join(root, 'chain.json'), 'utf8'));
  const cases = JSON.parse(readFileSync(join(root, 'cases.json'), 'utf8'));
  const seen = new Set();
  for (const c of cases) {
    if (seen.has(c.reason)) throw new Error(`auto/cases.json: duplicate reason ${c.reason}`);
    seen.add(c.reason);
    const tmp = mkdtempSync(join(tmpdir(), 'kalfa-parity-'));
    try {
      const reportPath = join(autoDir(tmp), chain.chainId, 'REPORT.md');
      writeReport(tmp, chain, { chainId: chain.chainId, ...c, reportPath });
      writeGolden(join(root, `report-${c.reason}.md`), readFileSync(reportPath, 'utf8'), [tmp]);
    } finally {
      rmSync(tmp, { recursive: true, force: true });
    }
  }
  counted('auto report cases', cases.length);
}

// (o) doctor: renderReport over each report of cases.json (the reports of
// tests/doctor-render.test.ts, one with every status, and an empty one),
// saving the text as <name>.txt.
function doctorCases() {
  const root = join(PARITY, 'doctor');
  const cases = JSON.parse(readFileSync(join(root, 'cases.json'), 'utf8'));
  const seen = new Set();
  for (const { name, report } of cases) {
    if (seen.has(name)) throw new Error(`doctor/cases.json: duplicate case ${name}`);
    seen.add(name);
    writeGolden(join(root, `${name}.txt`), renderReport(report));
  }
  counted('doctor render cases', cases.length);
}

// (p) cli: the commander program's help for every command, at width 80, as
// cli/help/<names joined by '-'>.txt; and for each argv of CLI_ERROR_CASES
// (each fails or exits while parsing, so no action runs), what a fresh
// program writes and its exit code. The argv list is written as
// cli/errors/cases.json, the results as expected.json. gc has no cases for
// bad --keep or --older-than values: gc.ts checks those in its action.
const CLI_ERROR_CASES = [
  [],
  ['--version'],
  ['-V'],
  ['--version', 'run'],
  ['--help'],
  ['-h'],
  ['help'],
  ['help', 'run'],
  ['help', 'queue'],
  ['help', 'queue', 'add'],
  ['help', 'bogus'],
  ['run', '--help'],
  ['run', '-h'],
  ['queue', 'add', '--help'],
  ['queue', 'help'],
  ['queue', 'help', 'add'],
  ['rnu'],
  ['bogus'],
  ['qeue'],
  ['--bogus'],
  ['run', '--bogus'],
  ['run', '--bogus=1'],
  ['run', '--plna'],
  ['run', '--no-artifact'],
  ['run', '-x'],
  ['run', '-vx'],
  ['run', '-V'],
  ['run', '--plan'],
  ['run', '-p'],
  ['spec'],
  ['spec', '--no-interveiw'],
  ['plan', '--out'],
  ['queue'],
  ['queue', '--bogus'],
  ['queue', 'add'],
  ['queue', 'add', 'x', '--bogus'],
  ['queue', 'ad'],
  ['queue', 'bogus'],
  ['queue', 'remove'],
  ['queue', 'skip'],
  ['status', '--interval'],
  ['panel', '--port'],
  ['auto', '--max-rounds', 'x'],
  ['auto', '--max-rounds', '-1'],
  ['auto', '--max-rounds', '1.5'],
  ['auto', '--max-rounds', ''],
  ['auto', '--max-rounds'],
  ['auto', '--max-goals', '0'],
  ['auto', '--max-goals', 'x'],
  ['auto', '--max-cost', 'abc'],
  ['auto', '--max-cost', '-1'],
  ['auto', '--max-cost', '1e999'],
  ['auto', '--fix-severity', 'trivial'],
  ['auto', '--fix-severity'],
  ['auto', '--resume', '--plan', 'p.json'],
  ['auto', '--plan', 'p.json', '--resume'],
  ['auto', '--resume', '--max-rounds', '2'],
  ['auto', '--resume', '--fix-severity', 'major'],
  ['auto', '--resume', '--max-cost', '5'],
  ['auto', '--resume', '--max-goals', '2'],
  ['auto', '--queue', '--plan', 'p.json'],
  ['auto', '--plan', 'p.json', '--queue'],
  ['gc', '--keep'],
  ['gc', '--older-than'],
  ['gc', '--bogus'],
  ['run', '--bogus', '--help'],
  ['auto', '--max-rounds', 'x', '--help'],
  ['--help', 'run'],
  ['--bogus', '-V'],
  ['auto', '--resume', '--plan', 'p', '--bogus'],
  ['auto', '--max-rounds', '9007199254740993'],
  ['auto', '--queue', '--resume', '--max-goals', '0'],
  ['run', '-p', '-V'],
  ['queue', 'add', '--help', 'x'],
  ['spec', '--help'],
  ['init', '--bogus'],
  ['help', 'help'],
  ['queue', 'help', 'bogus'],
];

async function cliCases() {
  const root = join(PARITY, 'cli');
  const helpDir = join(root, 'help');
  rmSync(helpDir, { recursive: true, force: true });
  mkdirSync(helpDir, { recursive: true });
  const width = { getOutHelpWidth: () => 80, getErrHelpWidth: () => 80 };
  // commander copies settings to a subcommand only when .command() is
  // called, so every command of the tree is configured by walking it.
  const walk = (cmd, visit, path = []) => {
    const names = [...path, cmd.name()];
    visit(cmd, names);
    for (const sub of cmd.commands) walk(sub, visit, names);
  };
  let helps = 0;
  walk(buildProgram(), (cmd, names) => {
    cmd.configureOutput(width);
    writeGolden(join(helpDir, `${names.join('-')}.txt`), cmd.helpInformation());
    helps += 1;
  });
  counted('cli help pages', helps);

  const errorsDir = join(root, 'errors');
  mkdirSync(errorsDir, { recursive: true });
  const cases = CLI_ERROR_CASES;
  writeGolden(join(errorsDir, 'cases.json'), json(cases));
  const results = [];
  for (const args of cases) {
    let stdout = '';
    let stderr = '';
    const program = buildProgram();
    walk(program, (cmd) => {
      cmd.exitOverride();
      cmd.configureOutput({
        ...width,
        writeOut: (text) => void (stdout += text),
        writeErr: (text) => void (stderr += text),
      });
    });
    let exitCode;
    try {
      await program.parseAsync(args, { from: 'user' });
    } catch (err) {
      if (!(err instanceof CommanderError)) throw err;
      exitCode = err.exitCode;
    }
    if (exitCode === undefined) throw new Error(`cli: ${JSON.stringify(args)} parsed without an error; an action ran`);
    results.push({ args, stdout, stderr, exitCode });
  }
  writeGolden(join(errorsDir, 'expected.json'), json(results));
  counted('cli parse-error cases', cases.length);
}

// The starter files `kalfa init` writes, as the templates hold them.
function initCases() {
  const root = join(PARITY, 'init');
  mkdirSync(root, { recursive: true });
  const files = [
    ['config-codex.yaml', exampleConfig({ codexAvailable: true })],
    ['config-no-codex.yaml', exampleConfig({ codexAvailable: false })],
    ['plan.json', EXAMPLE_PLAN],
    ['SKILL.md', AGENT_SKILL],
  ];
  for (const [name, text] of files) writeGolden(join(root, name), text);
  counted('init templates', files.length);
}

// (q) render: createRenderer over each event stream of events.json
// ("serial", and "parallel" whose run_start turns lanes on), in each mode:
// plain, verbose, jsonl and jsonl with verbose. The clock-read `at` of a
// jsonl line, always its first key, is replaced by RENDER_AT so the golden
// is deterministic; the Go test renders with that time. The script fails if
// any event type render.ts handles has no event in the serial stream.
const RENDER_AT = '2026-12-10T00:00:00.000Z';

function renderCases() {
  const root = join(PARITY, 'render');
  const streams = JSON.parse(readFileSync(join(root, 'events.json'), 'utf8'));
  const body = readFileSync(join(REPO, 'src', 'cli', 'render.ts'), 'utf8');
  const handled = [...body.matchAll(/case '([a-z_]+)':/g)].map((m) => m[1]);
  const present = new Set(streams.serial.map((e) => e.type));
  for (const type of handled) {
    if (!present.has(type)) throw new Error(`render/events.json: no ${type} event in the serial stream`);
  }
  const modes = {
    plain: { verbose: false, jsonl: false },
    verbose: { verbose: true, jsonl: false },
    jsonl: { verbose: false, jsonl: true },
    jsonlVerbose: { verbose: true, jsonl: true },
  };
  const expected = {};
  let n = 0;
  for (const [stream, events] of Object.entries(streams)) {
    expected[stream] = {};
    for (const [mode, opts] of Object.entries(modes)) {
      let out = '';
      const render = createRenderer({ ...opts, write: (text) => (out += text) });
      for (const event of events) render(event);
      if (opts.jsonl) out = out.replace(/^\{"at":"[^"]*"/gm, `{"at":"${RENDER_AT}"`);
      expected[stream][mode] = out;
      n++;
    }
  }
  writeGolden(join(root, 'expected.json'), json(expected));
  counted('render streams', n);
}

if (!existsSync(PARITY)) throw new Error(`${PARITY} does not exist`);
configCases();
planCases();
validateCases();
stateCases();
journalCases();
prompts();
review();
agents();
adr();
boardCases();
generate();
gc();
followupCases();
autoCases();
doctorCases();
initCases();
renderCases();
await cliCases();
