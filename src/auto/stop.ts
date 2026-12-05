import { existsSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { type LockInfo } from '../state/lock.js';

export const AUTO_STOP_POLL_MS = 100;

function requestPath(cwd: string, stateDir: string, lock: LockInfo): string {
  const started = Buffer.from(lock.startedAt).toString('hex');
  return join(cwd, stateDir, `auto-stop-${lock.pid}-${started}`);
}

export function requestAutoStop(cwd: string, stateDir: string, lock: LockInfo): void {
  try {
    writeFileSync(requestPath(cwd, stateDir, lock), '', { flag: 'wx' });
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== 'EEXIST') throw err;
  }
}

export function watchAutoStop(cwd: string, stateDir: string, lock: LockInfo, signal?: AbortSignal): {
  signal: AbortSignal;
  check(): void;
  close(): void;
} {
  const path = requestPath(cwd, stateDir, lock);
  const controller = new AbortController();
  const abort = (): void => controller.abort();
  const check = (): void => {
    if (!controller.signal.aborted && existsSync(path)) abort();
  };
  if (signal?.aborted) abort();
  else signal?.addEventListener('abort', abort, { once: true });
  const timer = setInterval(check, AUTO_STOP_POLL_MS).unref();
  return {
    signal: controller.signal,
    check,
    close(): void {
      clearInterval(timer);
      signal?.removeEventListener('abort', abort);
      try {
        rmSync(path, { force: true });
      } catch {
        // A request for this invocation cannot stop a later one.
      }
    },
  };
}
