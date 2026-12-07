import { existsSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { type LockInfo } from '../state/lock.js';

export const AUTO_STOP_POLL_MS = 100;
/** How many polls `kalfa stop` waits for the owner to release its lock. */
export const AUTO_STOP_WAIT_ATTEMPTS = 300;
/**
 * How long an acknowledgement stays readable. Every `kalfa stop` waiting on
 * the same owner must be able to read it, so it outlives the wait window by a
 * wide margin for slow polling; only older ones are pruned.
 */
export const AUTO_STOP_ACK_TTL_MS = 10 * AUTO_STOP_WAIT_ATTEMPTS * AUTO_STOP_POLL_MS;
const ACK_PREFIX = 'auto-stopped-';

function ownerKey(lock: LockInfo): string {
  return `${lock.pid}-${Buffer.from(lock.startedAt).toString('hex')}`;
}

function requestPath(cwd: string, stateDir: string, lock: LockInfo): string {
  return join(cwd, stateDir, `auto-stop-${ownerKey(lock)}`);
}

/** Written by the lock owner once a requested stop is saved as an interruption. */
function ackPath(cwd: string, stateDir: string, lock: LockInfo): string {
  return join(cwd, stateDir, `${ACK_PREFIX}${ownerKey(lock)}`);
}

/**
 * Whether the owner named by `lock` acknowledged a stop request by saving an
 * interruption checkpoint. The acknowledgement is not consumed: concurrent
 * `kalfa stop` calls wait on the same owner and each must read it. It is keyed
 * by that owner alone, so a leftover cannot acknowledge another invocation.
 */
export function readAutoStopAck(cwd: string, stateDir: string, lock: LockInfo): boolean {
  return existsSync(ackPath(cwd, stateDir, lock));
}

/** Removes acknowledgements older than `AUTO_STOP_ACK_TTL_MS`. Best effort. */
export function pruneAutoStopAcks(cwd: string, stateDir: string, now: Date = new Date()): void {
  const dir = join(cwd, stateDir);
  let names: string[];
  try {
    names = readdirSync(dir).filter((name) => name.startsWith(ACK_PREFIX));
  } catch {
    return;
  }
  for (const name of names) {
    try {
      const path = join(dir, name);
      if (now.getTime() - statSync(path).mtimeMs > AUTO_STOP_ACK_TTL_MS) rmSync(path, { force: true });
    } catch {
      // A stray acknowledgement only costs a file; it cannot acknowledge another owner.
    }
  }
}

export function requestAutoStop(cwd: string, stateDir: string, lock: LockInfo, now?: Date): void {
  pruneAutoStopAcks(cwd, stateDir, now);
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
