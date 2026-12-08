import { describe, expect, it } from 'vitest';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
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

/** docs/QUEUE.md Q2: the queue's end always fires, like a chain's, whatever `on` lists. */
describe('notify: queue_end', () => {
  it('fires with KALFA_EVENT=queue_end even when on lists no queue event', async () => {
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-notify-queue-'));
    try {
      const out = join(dir, 'received.json');
      const hook = join(dir, 'hook.cjs');
      writeFileSync(
        hook,
        `const fs = require('node:fs');
         const payload = JSON.parse(fs.readFileSync(0, 'utf8'));
         fs.writeFileSync(${JSON.stringify(out)}, JSON.stringify({ payload, env: process.env.KALFA_EVENT }));`,
        'utf8',
      );
      const config = NotifySchema.parse({ command: `"${process.execPath}" "${hook}"`, on: ['failed'], timeout_ms: 20_000 });
      const warning = await notify(
        config,
        {
          event: 'queue_end', runId: 'q1', queueId: 'q1', reason: 'no_pending', done: 2, failed: 1,
          costUsd: 1.5, finalBranch: 'kalfa/q', reportPath: '.kalfa/queue/q1/REPORT.md',
          paths: { tasks: 't', blocked: 'b', journal: 'j', adrs: 'a' },
        },
        dir,
      );

      expect(warning).toBeUndefined();
      const received = JSON.parse(readFileSync(out, 'utf8')) as { payload: Record<string, unknown>; env: string };
      expect(received.env).toBe('queue_end');
      expect(received.payload).toMatchObject({
        event: 'queue_end', queueId: 'q1', reason: 'no_pending', done: 2, failed: 1, costUsd: 1.5,
        finalBranch: 'kalfa/q', reportPath: '.kalfa/queue/q1/REPORT.md',
      });
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 30_000);
});
