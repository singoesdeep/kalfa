import { describe, expect, it } from 'vitest';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { notify } from '../src/cli/notify.js';
import { NotifySchema } from '../src/config/schema.js';

/**
 * SPEC R4. The hook's stderr ends up in the warning Kalfa prints. A character
 * whose bytes arrive in two chunks must survive the trip intact.
 */
describe('notify: a multi-byte character split across stderr chunks', () => {
  it('arrives intact in the warning', async () => {
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-notify-utf8-'));
    try {
      const path = join(dir, 'hook.cjs');
      writeFileSync(
        path,
        `const s = Buffer.from('\u015f', 'utf8');
         process.stdin.resume();
         process.stderr.write(Buffer.concat([Buffer.from('b'), s.subarray(0, 1)]));
         setTimeout(() => {
           process.stderr.write(Buffer.concat([s.subarray(1), Buffer.from('y')]));
           process.exit(3);
         }, 300);`,
        'utf8',
      );
      const config = NotifySchema.parse({ command: `node "${path}"` });
      const warning = await notify(
        config,
        {
          event: 'completed',
          runId: 'r',
          paths: { tasks: 't', blocked: 'b', journal: 'j', adrs: 'a' },
        },
        dir,
      );

      expect(warning).toBe('notify command exited 3: bşy');
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 30_000);
});
