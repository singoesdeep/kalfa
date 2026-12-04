import type { ChildProcess, SpawnOptions } from 'node:child_process';
import type { IncomingHttpHeaders } from 'node:http';
import type { SseStream } from './sse.js';

/**
 * The contract between the panel's server and its route modules
 * (`app.ts`, `data.ts`, `jobs.ts`). A route module exports
 * `routes(ctx: PanelContext): Route[]`; the server owns everything that is
 * the same for every route — the Host, Origin and token checks, the security
 * headers, body parsing and limits, path matching and error formatting — so a
 * route only says what it answers. See docs/adr/0025.
 */

/** Starts a process. `node:child_process` `spawn` by default; tests pass a fake. */
export type Spawner = (command: string, args: readonly string[], options: SpawnOptions) => ChildProcess;

/** The time, injectable so tests can fix it. */
export interface Clock {
  /** Milliseconds since the epoch, like `Date.now()`. */
  now(): number;
}

/** How to start the same CLI that is running the panel. */
export interface CliInvocation {
  /** `process.execPath`. */
  execPath: string;
  /** `process.execArgv` (carries `--import tsx` under the dev entry point). */
  execArgv: readonly string[];
  /** The CLI entry script, `process.argv[1]` of the panel process. */
  entry: string;
}

export interface PanelContext {
  /** The repository the panel serves; every command runs here. */
  readonly cwd: string;
  /**
   * The state directory's name relative to `cwd` (`.kalfa`), in the same form
   * the rest of the code base takes it (`ensureStateDir(cwd, stateDir)`).
   */
  readonly stateDir: string;
  /** Kalfa's version. */
  readonly version: string;
  readonly spawner: Spawner;
  readonly clock: Clock;
  readonly cli: CliInvocation;
  /**
   * Register cleanup that must run when the server closes — a file watcher,
   * a timer, a child process. `close()` awaits every one of them.
   */
  onClose(fn: () => void | Promise<void>): void;
}

export type Method = 'GET' | 'POST';

export interface RouteRequest {
  /** `:name` segments of the route's path, percent-decoded. */
  readonly params: Readonly<Record<string, string>>;
  readonly query: URLSearchParams;
  /**
   * The parsed JSON body of a POST (`undefined` when the body was empty, and
   * for GET). Untrusted: validate it before use.
   */
  readonly body: unknown;
  readonly headers: IncomingHttpHeaders;
  /** Aborted when the client disconnects or the server closes. */
  readonly signal: AbortSignal;
}

export type RouteResponse =
  | { readonly kind: 'json'; readonly status: number; readonly body: unknown }
  | { readonly kind: 'text'; readonly status: number; readonly body: string; readonly contentType: string }
  | { readonly kind: 'sse'; readonly start: (stream: SseStream) => void | Promise<void> };

export interface Route {
  readonly method: Method;
  /** A path such as `/api/runs/:runId/artifact`; `:name` matches one segment. */
  readonly path: string;
  /**
   * A server-sent-event endpoint. `EventSource` cannot send headers, so these
   * routes also accept the token as `?token=`. No other route does.
   */
  readonly stream?: boolean;
  handle(req: RouteRequest): RouteResponse | Promise<RouteResponse>;
}

export const json = (body: unknown, status = 200): RouteResponse => ({ kind: 'json', status, body });

export const text = (
  body: string,
  status = 200,
  contentType = 'text/plain; charset=utf-8',
): RouteResponse => ({ kind: 'text', status, body, contentType });

export const sse = (start: (stream: SseStream) => void | Promise<void>): RouteResponse => ({
  kind: 'sse',
  start,
});

/**
 * Thrown from a handler to answer with an error status. The server turns it
 * into `{ "error": { "code", "message" } }`. Anything else thrown is a 500.
 */
export class HttpError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
    this.name = 'HttpError';
  }
}

/**
 * Match a request path against a route path. Returns the decoded params, or
 * `undefined` when it does not match (or a parameter does not decode).
 */
export function matchPath(pattern: string, path: string): Record<string, string> | undefined {
  const want = pattern.split('/');
  const got = path.split('/');
  if (want.length !== got.length) return undefined;
  const params: Record<string, string> = {};
  for (const [i, w] of want.entries()) {
    const g = got[i] as string;
    if (w.startsWith(':')) {
      if (g === '') return undefined;
      try {
        params[w.slice(1)] = decodeURIComponent(g);
      } catch {
        return undefined;
      }
    } else if (w !== g) {
      return undefined;
    }
  }
  return params;
}
