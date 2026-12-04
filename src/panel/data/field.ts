/**
 * How every read-API field that comes from a file is shaped (ADR 0030):
 *
 *   - the value, when the file exists and parses;
 *   - `null`, when the file is missing — an empty state, not an error;
 *   - `{ problem: "<message>" }`, when the file exists and cannot be read as
 *     what it should be.
 *
 * A broken file is reported where it belongs, next to the fields that did
 * read, so one bad file never turns the whole response into a 500.
 */
export interface Problem {
  problem: string;
}

export type Field<T> = T | null | Problem;

export const problem = (err: unknown): Problem => ({
  problem: err instanceof Error ? err.message : String(err),
});

export const isProblem = (value: unknown): value is Problem =>
  typeof value === 'object' && value !== null && 'problem' in value;

/** Run `fn`; anything it throws becomes a `problem`. */
export function attempt<T>(fn: () => T): T | Problem {
  try {
    return fn();
  } catch (err) {
    return problem(err);
  }
}

/** Run `fn`, swallowing failure: for facts that are optional by nature (git branch, HEAD). */
export function optional<T>(fn: () => T): T | null {
  try {
    return fn();
  } catch {
    return null;
  }
}
