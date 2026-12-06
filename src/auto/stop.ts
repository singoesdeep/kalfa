import { existsSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { type LockInfo } from '../state/lock.js';

export const AUTO_STOP_POLL_MS = 100;

function ownerKey(lock: LockInfo): string {
  return `${lock.pid}-${Buffer.from(lock.startedAt).toString('hex')}`;
}

function requestPath(cwd: string, stateDir: string, lock: LockInfo): string {
  return join(cwd, stateDir, `auto-stop-${ownerKey(lock)}`);
}

/** Written by the lock owner once a requested stop is saved as an interruption. */
function ackPath(cwd: string, stateDir: string, lock: LockInfo): string {
  return join(cwd, stateDir, `auto-stopped-${ownerKey(lock)}`);
}

/**
 * Whether the owner named by `lock` acknowledged a stop request by saving an
 * interruption checkpoint. The acknowledgement is consumed.
 */
export function takeAutoStopAck(cwd: string, stateDir: string, lock: LockInfo): boolean {
  const path = ackPath(cwd, stateDir, lock);
  if (!existsSync(path)) return false;
  try {
    rmSync(path, { force: true });
  } catch {
    // Keyed by this owner alone, so a leftover cannot acknowledge another.
  }
  return true;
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
  /**
   * Ends the watch. With `interruptionSaved`, a pending stop request is
   * acknowledged before the caller releases its lock.
   */
  close(interruptionSaved?: boolean): void;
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
    close(interruptionSaved = false): void {
      clearInterval(timer);
      signal?.removeEventListener('abort', abort);
      if (interruptionSaved && existsSync(path)) {
        try {
          writeFileSync(ackPath(cwd, stateDir, lock), '');
        } catch {
          // Unacknowledged, `kalfa stop` reports that no interruption was recorded.
        }
      }
      try {
        rmSync(path, { force: true });
      } catch {
        // A request for this invocation cannot stop a later one.
      }
    },
  };
}
