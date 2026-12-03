import { spawn, type ChildProcess } from 'node:child_process';
import { descendantsOf, listProcesses, parseProcessTable } from '../runner/stop.js';

/**
 * Ending a spawned child and everything it started, shared by the agent
 * runner (`runProcess` in `agents/provider.ts`) and the gate runner
 * (`runShell` in `gates/gates.ts`).
 */

/**
 * How long to wait for stdio to drain after the child has exited.
 *
 * `close` is the correct event to resolve on — it means the process is gone
 * AND its pipes are done — but it can never arrive (see `killTree`), and an
 * unattended runner that waits forever for it is worse than one that resolves
 * a few bytes short. Long enough for an ordinary flush, short enough that a
 * stuck pipe costs seconds instead of the night.
 */
export const STDIO_DRAIN_MS = 2000;

export interface KillTreeOptions {
  /**
   * POSIX only: also SIGKILL every descendant found with `ps` (the listing
   * `kalfa stop` uses), not just the child. Windows always takes the tree.
   */
  descendants?: boolean;
  /**
   * Windows only: if `taskkill` cannot be started or exits nonzero while the
   * child is still running, kill the child itself. Only the shell dies, not
   * the tree, but its `exit` is what starts the caller's bounded drain; left
   * alive, nothing would ever settle. Gates ask for it; the agent runner keeps
   * the plain fire-and-forget `taskkill`.
   */
  fallback?: boolean;
}

/**
 * Kill a child and everything it started.
 *
 * On Windows `spawn` with a shell runs through `cmd.exe`, so the real command
 * is a *grandchild*, and `child.kill()` kills only the shell. That is not a
 * tidiness problem, it is the bug that hung a live run: the orphaned process
 * kept the inherited stdout and stderr pipes open, `close` never fired, and
 * the promise waiting on it never settled. The timeout fired on schedule and
 * could not save it, because its own escape route ran through the same pipe.
 *
 * `taskkill /T` walks the tree. On POSIX the agent runner spawns the binary
 * directly — no shell wrapper — so the child is the agent and a plain kill
 * reaches it. (Anything the agent itself spawned survives on POSIX; that is a
 * smaller problem than changing process-group semantics for Ctrl-C.) Gates do
 * run through `sh -c`, so they ask for `descendants` as well.
 */
export function killTree(child: ChildProcess, opts: KillTreeOptions = {}): void {
  if (child.pid === undefined) return;
  if (process.platform === 'win32') {
    try {
      // Nothing is reported: this runs on a timeout path where there is nobody
      // to report to, and a failure here must not replace the real outcome.
      // With `fallback`, a failed taskkill still kills the shell (see above).
      const taskkill = spawn('taskkill', ['/PID', String(child.pid), '/T', '/F'], {
        stdio: 'ignore',
      });
      let fellBack = false;
      const fallBack = (): void => {
        if (!opts.fallback || fellBack) return;
        fellBack = true;
        if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
      };
      taskkill.on('error', fallBack);
      taskkill.on('exit', (code) => {
        if (code !== 0) fallBack();
      });
    } catch {
      child.kill('SIGKILL');
    }
    return;
  }
  if (opts.descendants) {
    let descendants: number[] = [];
    try {
      // Listed before anything is killed: once the shell dies its children
      // are reparented and no longer show up under its pid.
      descendants = descendantsOf(child.pid, parseProcessTable(listProcesses()));
    } catch {
      // No `ps`: the child itself is still killed below, and the bounded
      // drain keeps a surviving descendant from holding the caller hostage.
    }
    for (const pid of [...descendants].reverse()) {
      try {
        process.kill(pid, 'SIGKILL');
      } catch {
        // Already gone, or not ours to signal: nothing more to do here.
      }
    }
  }
  child.kill('SIGKILL');
}
