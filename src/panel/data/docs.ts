import { readdirSync, readFileSync, realpathSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { ADR_DIR, parseAdr, type AdrEntry } from '../../adr/adr.js';
import { REVIEW_DIR } from '../../followup/followup.js';
import type { RunRecord } from '../../types.js';
import { isProblem, type Field } from './field.js';
import { confine, isDir, notFound, readTextCapped, type TextFile } from './paths.js';

/**
 * The operator documents the panel may serve, and nothing else.
 *
 * The list is the allow-list: `GET /api/docs/file` looks the request up in it
 * by `{root, path}` and refuses anything it does not find, so the route can
 * never become a way to read arbitrary repository files.
 */

export type DocRoot = 'repo' | 'worktree';
export type DocKind = 'adr' | 'spec' | 'prd' | 'review' | 'tasks' | 'blocked';

export interface DocEntry {
  root: DocRoot;
  /** Relative to the root, `/`-separated. */
  path: string;
  kind: DocKind;
  size: number;
  /** ADRs only. */
  number?: number;
  title?: string;
  status?: string;
}

/** Documents are operator prose; anything past this is cut and flagged. */
export const DOC_LIMIT = 2 * 1024 * 1024;

const posix = (...parts: string[]): string => parts.join('/');
const ADR_POSIX = ADR_DIR.split(/[\\/]/).join('/');
const REVIEW_POSIX = REVIEW_DIR.split(/[\\/]/).join('/');

/**
 * A document is listed only when it is a regular file at exactly the path it
 * is listed under. A symlink is refused even when it points inside the root:
 * `docs/review/x.md -> ../../.env` would otherwise serve `.env`.
 */
function locate(base: string, path: string): string | undefined {
  const file = confine(base, path);
  if (!file) return undefined;
  try {
    return file === join(realpathSync(base), ...path.split('/')) ? file : undefined;
  } catch {
    return undefined;
  }
}

function add(out: DocEntry[], base: string, entry: Omit<DocEntry, 'size'>): void {
  const file = locate(base, entry.path);
  if (!file) return;
  out.push({ ...entry, size: statSync(file).size });
}

/**
 * The numbered records in `<base>/docs/adr/`, each read only after `locate`
 * approved its path — never through a symlink. A `docs/adr` that is missing,
 * a file, or unreadable has no records.
 */
function approvedAdrs(base: string): AdrEntry[] {
  let names: string[];
  try {
    names = readdirSync(join(base, ADR_DIR), { withFileTypes: true })
      .filter((d) => d.isFile())
      .map((d) => d.name);
  } catch {
    return [];
  }
  const found: AdrEntry[] = [];
  for (const name of names) {
    if (!parseAdr(name, '')) continue;
    const file = locate(base, posix(ADR_POSIX, name));
    if (!file) continue;
    try {
      const entry = parseAdr(name, readFileSync(file, 'utf8'));
      if (entry) found.push(entry);
    } catch {
      // Gone or unreadable since it was located: not listed.
    }
  }
  return found.sort((a, b) => a.number - b.number);
}

function adrs(out: DocEntry[], base: string, root: DocRoot): void {
  for (const adr of approvedAdrs(base)) {
    add(out, base, {
      root,
      path: posix(ADR_POSIX, adr.file),
      kind: 'adr',
      number: adr.number,
      title: adr.title,
      status: adr.status,
    });
  }
}

/** The directory each root names, for the current run. */
export function docRoots(cwd: string, run: Field<RunRecord>): Partial<Record<DocRoot, string>> {
  const roots: Partial<Record<DocRoot, string>> = { repo: cwd };
  if (run && !isProblem(run) && run.worktree && isDir(run.worktree)) roots.worktree = run.worktree;
  return roots;
}

export function listDocs(cwd: string, run: Field<RunRecord>): DocEntry[] {
  const out: DocEntry[] = [];
  const roots = docRoots(cwd, run);

  adrs(out, cwd, 'repo');
  add(out, cwd, { root: 'repo', path: posix('docs', 'SPEC.md'), kind: 'spec' });
  add(out, cwd, { root: 'repo', path: posix('docs', 'PRD.md'), kind: 'prd' });
  const reviews = join(cwd, REVIEW_DIR);
  if (isDir(reviews)) {
    for (const name of readdirSync(reviews).filter((n) => n.endsWith('.md')).sort()) {
      add(out, cwd, { root: 'repo', path: posix(REVIEW_POSIX, name), kind: 'review' });
    }
  }

  // A worktree run keeps its bookkeeping in the worktree; a run made in the
  // checkout itself (isolation: none) keeps it here.
  const hasRun = !!run && !isProblem(run);
  const bookkeeping: { base: string; root: DocRoot } | undefined = roots.worktree
    ? { base: roots.worktree, root: 'worktree' }
    : hasRun && !run.worktree
      ? { base: cwd, root: 'repo' }
      : undefined;
  if (bookkeeping) {
    add(out, bookkeeping.base, { root: bookkeeping.root, path: 'TASKS.md', kind: 'tasks' });
    add(out, bookkeeping.base, { root: bookkeeping.root, path: 'BLOCKED.md', kind: 'blocked' });
  }
  if (roots.worktree) adrs(out, roots.worktree, 'worktree');
  return out;
}

export interface DocBody extends TextFile {
  root: DocRoot;
  path: string;
  kind: DocKind;
}

/** One listed document; 404 for anything `listDocs` would not list. */
export function readDoc(cwd: string, run: Field<RunRecord>, root: string | null, path: string | null): DocBody {
  const entry = listDocs(cwd, run).find((d) => d.root === root && d.path === path);
  const base = entry ? docRoots(cwd, run)[entry.root] : undefined;
  const file = entry && base ? locate(base, entry.path) : undefined;
  if (!entry || !file) throw notFound('no such document — only the documents GET /api/docs lists are served');
  return { root: entry.root, path: entry.path, kind: entry.kind, ...readTextCapped(file, DOC_LIMIT) };
}
