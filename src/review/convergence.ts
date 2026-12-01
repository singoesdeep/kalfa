import type { ReviewFinding } from '../types.js';

/**
 * A review loop that cannot converge.
 *
 * Seen on a real run: the gates passed on every attempt, and every review
 * blocked, each time on edge cases nobody had raised before. The builder fixed
 * each round correctly, which only gave the reviewer new code to find the
 * next edge case in. Three attempts later the task blocked as "no attempt
 * passed verification", which reads like broken work when the work was fine
 * and the bar kept moving.
 *
 * The shape is: every attempt reached review (so its gates were green), every
 * review blocked, and no blocking finding repeated an earlier attempt's. A
 * repeat means the builder failed to fix something, which is an ordinary
 * failure. All-new means the reviewer is not converging on the work.
 */
export interface NonConvergence {
  /** How many attempts were reviewed and blocked. */
  attempts: number;
  /** Blocking findings per attempt, in order. */
  blockingPerAttempt: number[];
}

const MIN_WORD = 3;

function words(text: string): Set<string> {
  return new Set(
    text
      .toLowerCase()
      .split(/[^\p{L}\p{N}_]+/u)
      .filter((w) => w.length >= MIN_WORD),
  );
}

function normFile(file: string | undefined): string | undefined {
  return file?.replace(/\\/g, '/').replace(/^\.\//, '').toLowerCase();
}

/**
 * Whether two findings are the same complaint. Reviewers rephrase, so this is
 * deliberately loose: the same file (or no file on either side) and half the
 * summary's words in common. Erring towards "same" is erring towards an
 * ordinary block, never towards calling a real failure non-convergence.
 */
export function sameFinding(a: ReviewFinding, b: ReviewFinding): boolean {
  const fa = normFile(a.file);
  const fb = normFile(b.file);
  if (fa && fb && fa !== fb) return false;
  const wa = words(a.summary);
  const wb = words(b.summary);
  if (wa.size === 0 || wb.size === 0) return a.summary.trim().toLowerCase() === b.summary.trim().toLowerCase();
  let shared = 0;
  for (const w of wa) if (wb.has(w)) shared += 1;
  return shared / Math.min(wa.size, wb.size) >= 0.5;
}

/**
 * @param rounds the blocking findings of each attempt that reached review,
 *   in order. The caller passes these only when EVERY attempt of the task
 *   reached review and blocked there; a gate failure in between is a
 *   different story.
 */
export function detectNonConvergence(rounds: ReviewFinding[][]): NonConvergence | undefined {
  if (rounds.length < 2) return undefined;
  if (rounds.some((r) => r.length === 0)) return undefined;
  for (let i = 1; i < rounds.length; i += 1) {
    const earlier = rounds.slice(0, i).flat();
    if (rounds[i]!.some((f) => earlier.some((e) => sameFinding(f, e)))) return undefined;
  }
  return { attempts: rounds.length, blockingPerAttempt: rounds.map((r) => r.length) };
}
