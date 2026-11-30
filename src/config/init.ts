import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { resolveExecutable } from '../doctor/doctor.js';
import { AGENT_SKILL, EXAMPLE_CONFIG, EXAMPLE_PLAN, exampleConfig, SETUP_PLACEHOLDER } from './templates.js';
import { detectSetup } from '../runner/workspace.js';

/**
 * What `kalfa init` puts in a repository, in the order it reports them.
 *
 * The agent skill is written per-project rather than into the user's home
 * directory, and once per agent CLI rather than symlinked from one copy: a
 * symlink checked into a repository does not survive Windows or a tarball, and
 * these files are meant to be committed so a teammate's agent finds them too.
 *
 * This is the codex-reviewer set; `starterFiles` picks the config by what is
 * installed.
 */
export const STARTER_FILES: ReadonlyArray<readonly [string, string]> = [
  ['kalfa.yaml', EXAMPLE_CONFIG],
  ['kalfa.plan.json', EXAMPLE_PLAN],
  ['.claude/skills/kalfa/SKILL.md', AGENT_SKILL],
  ['.agents/skills/kalfa/SKILL.md', AGENT_SKILL],
];

/**
 * The starter files for this machine.
 *
 * Without codex on PATH, a config naming a codex reviewer would fail `doctor`
 * and every review, so the reviewer becomes claude — a different, stronger
 * model than the builder, read-only — and the file says why a different
 * vendor would still be better.
 */
export function starterFiles(codexAvailable: boolean): ReadonlyArray<readonly [string, string]> {
  return STARTER_FILES.map(([rel, content]) =>
    rel === 'kalfa.yaml' ? ([rel, exampleConfig({ codexAvailable })] as const) : ([rel, content] as const),
  );
}

/** Whether the codex CLI resolves on PATH, by the same rules doctor uses. */
export function codexOnPath(cwd: string): boolean {
  return resolveExecutable('codex', cwd) !== undefined;
}

export interface StarterFile {
  /** Repo-relative, forward-slashed — what gets printed. */
  path: string;
  written: boolean;
}

/**
 * Never overwrite without `force`: `init` is the command people re-run to get
 * the skill after upgrading kalfa, and an edited kalfa.yaml is the last thing
 * that should be silently reset when they do.
 *
 * `codexAvailable` is detected from PATH when not given; tests pass it.
 */
export function writeStarterFiles(
  cwd: string,
  force = false,
  codexAvailable: boolean = codexOnPath(cwd),
): StarterFile[] {
  return starterFiles(codexAvailable).map(([rel, content]) => {
    const path = resolve(cwd, rel);
    if (existsSync(path) && !force) return { path: rel, written: false };
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, rel === 'kalfa.yaml' ? configFor(cwd, content) : content, 'utf8');
    return { path: rel, written: true };
  });
}

/**
 * The starter config, with `isolation.setup` filled in from the lockfile.
 *
 * A worktree run starts in a bare checkout. Leaving `setup` empty in a project
 * with a lockfile means every gate fails on missing dependencies, for every
 * task, for the whole night — so `init` writes the install command it can see
 * rather than leaving the user to remember it.
 */
export function configFor(cwd: string, base: string = EXAMPLE_CONFIG): string {
  const setup = detectSetup(cwd);
  if (setup.length === 0) return base;
  return base.replace(
    SETUP_PLACEHOLDER,
    `  setup: [${setup.map((c) => JSON.stringify(c)).join(', ')}]\n`,
  );
}
