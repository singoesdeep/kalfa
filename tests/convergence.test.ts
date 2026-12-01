import { describe, expect, it } from 'vitest';
import { detectNonConvergence, sameFinding } from '../src/review/convergence.js';
import type { ReviewFinding } from '../src/types.js';

const f = (summary: string, file?: string): ReviewFinding => ({ severity: 'major', summary, ...(file ? { file } : {}) });

describe('sameFinding', () => {
  it('matches a rephrased complaint about the same file', () => {
    expect(
      sameFinding(
        f('parser drops the last hunk when the diff is truncated', 'src/diff.ts'),
        f('Truncated diff: the last hunk is dropped by the parser', './src/diff.ts'),
      ),
    ).toBe(true);
  });

  it('does not match different complaints', () => {
    expect(sameFinding(f('quoted paths with tabs are not unescaped'), f('binary file headers lose the rename'))).toBe(
      false,
    );
  });

  it('does not match the same words about different files', () => {
    expect(sameFinding(f('missing null check', 'a.ts'), f('missing null check', 'b.ts'))).toBe(false);
  });
});

describe('detectNonConvergence', () => {
  it('reports every round blocked on something new', () => {
    const nc = detectNonConvergence([
      [f('quoted paths with tabs are not unescaped')],
      [f('binary file headers lose the rename'), f('CRLF in hunk headers miscounts lines')],
      [f('mode-only changes are reported as edits')],
    ]);
    expect(nc).toEqual({ attempts: 3, blockingPerAttempt: [1, 2, 1] });
  });

  it('is an ordinary failure when a finding comes back', () => {
    expect(
      detectNonConvergence([
        [f('quoted paths with tabs are not unescaped')],
        [f('binary file headers lose the rename')],
        [f('quoted paths containing tabs still are not unescaped')],
      ]),
    ).toBeUndefined();
  });

  it('needs at least two rounds', () => {
    expect(detectNonConvergence([[f('anything')]])).toBeUndefined();
  });
});
