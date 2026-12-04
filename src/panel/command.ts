import * as git from '../git/git.js';
import { PortInUseError, createPanelServer, type PanelServer, type PanelServerOptions } from './server.js';

export const DEFAULT_PANEL_PORT = 4517;

export interface PanelCommandOptions extends Omit<PanelServerOptions, 'port'> {
  /** As typed after `--port`. */
  port: string;
  write: (text: string) => void;
  /** Aborted on Ctrl-C: the panel closes and the command returns 0. */
  signal: AbortSignal;
  /** Called once the server is listening; tests use it to reach the server. */
  onListening?: (server: PanelServer) => void;
}

/** `--port` as a number from 0 to 65535, or `undefined`. */
export function parsePort(value: string): number | undefined {
  if (!/^\d{1,5}$/.test(value.trim())) return undefined;
  const n = Number(value);
  return n <= 65535 ? n : undefined;
}

/**
 * `kalfa panel`: serve the panel until the signal fires, then close it.
 * Returns the exit code. Closing the panel never touches a run — a run
 * started from it was spawned detached and outlives it.
 */
export async function runPanelCommand(opts: PanelCommandOptions): Promise<number> {
  const { port: portText, write, signal, onListening, ...serverOpts } = opts;
  const refuse = (message: string): number => {
    write(`kalfa: ${message}\n`);
    return 1;
  };

  if (!git.isRepo(opts.cwd)) {
    return refuse('not a git repository — run the panel from inside the repo you want to watch');
  }
  const port = parsePort(portText);
  if (port === undefined) return refuse(`--port must be a whole number from 0 to 65535, not "${portText}"`);

  const server = createPanelServer({ ...serverOpts, port });
  try {
    await server.listen();
  } catch (err) {
    if (err instanceof PortInUseError) return refuse(err.message);
    throw err;
  }

  write(`kalfa panel  ${server.url}\n`);
  write('Ctrl-C stops the panel. It does not stop a run.\n');
  onListening?.(server);

  await new Promise<void>((resolve) => {
    if (signal.aborted) resolve();
    else signal.addEventListener('abort', () => resolve(), { once: true });
  });
  await server.close();
  return 0;
}
