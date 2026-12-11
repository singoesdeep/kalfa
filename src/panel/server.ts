import { spawn } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import { extname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { STATE_DIR } from '../state/dir.js';
import { VERSION } from '../version.js';
import { buildRoutes } from './app.js';
import {
  HttpError,
  matchPath,
  type Clock,
  type CliInvocation,
  type PanelContext,
  type Route,
  type RouteResponse,
  type Spawner,
} from './route.js';
import {
  LOOPBACK,
  SECURITY_HEADERS,
  createToken,
  hostAllowed,
  originAllowed,
  resolveInside,
  tokenMatches,
} from './security.js';
import { openSse, type SseStream } from './sse.js';

/** Request bodies larger than this are refused with 413. */
export const MAX_BODY_BYTES = 1024 * 1024;

/**
 * The panel UI: `internal/panelui/ui` under tsx (the tree the Go binary
 * embeds, ADR 0305), `dist/panel/ui` when built.
 */
export const DEFAULT_UI_DIR = fileURLToPath(
  new URL(import.meta.url.endsWith('.ts') ? '../../internal/panelui/ui/' : './ui/', import.meta.url),
);

const CONTENT_TYPES: Readonly<Record<string, string>> = {
  '.html': 'text/html; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
};

export interface PanelServerOptions {
  cwd: string;
  /** 0 picks a free port. */
  port: number;
  stateDir?: string;
  version?: string;
  /** Fixed in tests; a fresh 256-bit token otherwise. */
  token?: string;
  spawner?: Spawner;
  clock?: Clock;
  cli?: CliInvocation;
  uiDir?: string;
  /** Replaces the route table; tests use it to exercise the server's own rules. */
  routes?: (ctx: PanelContext) => Route[];
}

export interface PanelServer {
  /** Start listening on 127.0.0.1. Resolves with the bound port. */
  listen(): Promise<number>;
  /** Stop: end every stream, run every cleanup, drop every connection. */
  close(): Promise<void>;
  /** `http://127.0.0.1:<port>/?token=<token>`, once listening. */
  readonly url: string;
  readonly origin: string;
  readonly token: string;
  readonly port: number;
  /** The listening address, for checking it is loopback. */
  address(): AddressInfo | undefined;
}

export class PortInUseError extends Error {
  constructor(readonly port: number) {
    super(`port ${port} is already in use — pick another with --port <n>, or --port 0 for any free port`);
    this.name = 'PortInUseError';
  }
}

export function createPanelServer(opts: PanelServerOptions): PanelServer {
  const token = opts.token ?? createToken();
  const uiDir = opts.uiDir ?? DEFAULT_UI_DIR;
  const cleanups: Array<() => void | Promise<void>> = [];
  const streams = new Set<SseStream>();
  const aborters = new Set<AbortController>();
  let port = 0;

  const ctx: PanelContext = {
    cwd: opts.cwd,
    stateDir: opts.stateDir ?? STATE_DIR,
    version: opts.version ?? VERSION,
    spawner: opts.spawner ?? (spawn as Spawner),
    clock: opts.clock ?? { now: () => Date.now() },
    cli: opts.cli ?? {
      execPath: process.execPath,
      execArgv: process.execArgv,
      entry: process.argv[1] ?? '',
    },
    onClose: (fn) => void cleanups.push(fn),
  };
  const routes = (opts.routes ?? buildRoutes)(ctx);

  /**
   * The checks every request passes before anything else: security headers,
   * then Host (403), then Origin (403). Returns `fail` when the request may go
   * on, or `undefined` once it has been answered.
   */
  const admit = (
    req: IncomingMessage,
    res: ServerResponse,
  ): ((status: number, code: string, message: string) => void) | undefined => {
    for (const [name, value] of Object.entries(SECURITY_HEADERS)) res.setHeader(name, value);
    res.setHeader('Cache-Control', 'no-store');

    const fail = (status: number, code: string, message: string): void => {
      sendJson(res, status, { error: { code, message } });
    };

    const host = req.headers.host;
    if (!hostAllowed(host, port)) {
      fail(403, 'forbidden_host', 'the Host header does not name this panel');
      return undefined;
    }
    const origin = req.headers.origin;
    if (!originAllowed(typeof origin === 'string' ? origin : undefined, port, host)) {
      fail(403, 'forbidden_origin', 'requests from another origin are refused');
      return undefined;
    }
    return fail;
  };

  const handler = async (req: IncomingMessage, res: ServerResponse): Promise<void> => {
    const fail = admit(req, res);
    if (!fail) return;

    // The raw target, not a WHATWG URL: URL parsing would resolve `..` and
    // turn `\` into `/` before the path guard could see them.
    const target = req.url ?? '/';
    const q = target.indexOf('?');
    const path = q === -1 ? target : target.slice(0, q);
    const query = new URLSearchParams(q === -1 ? '' : target.slice(q + 1));

    if (path === '/api' || path.startsWith('/api/')) {
      const matches = routes
        .map((route) => ({ route, params: matchPath(route.path, path) }))
        .filter((m): m is { route: Route; params: Record<string, string> } => m.params !== undefined);

      const match = matches.find((m) => m.route.method === req.method);

      // `?token=` stands in for the header only on the stream route this
      // method selects: a POST sharing a stream's path must send the header.
      const header = req.headers['x-kalfa-token'];
      const authorised =
        tokenMatches(token, typeof header === 'string' ? header : undefined) ||
        (match?.route.stream === true && tokenMatches(token, query.get('token')));
      if (!authorised) {
        drain(req);
        return fail(401, 'unauthorized', 'missing or wrong token — open the URL `kalfa panel` printed');
      }

      if (matches.length === 0) {
        drain(req);
        return fail(404, 'not_found', `no such endpoint: ${path}`);
      }
      if (!match) {
        drain(req);
        res.setHeader('Allow', [...new Set(matches.map((m) => m.route.method))].join(', '));
        return fail(405, 'method_not_allowed', `${req.method ?? ''} is not allowed here`);
      }

      let body: unknown;
      if (req.method === 'POST') {
        const type = (req.headers['content-type'] ?? '').split(';')[0]?.trim().toLowerCase();
        if (type !== 'application/json') {
          drain(req);
          return fail(415, 'unsupported_media_type', 'POST bodies must be content-type: application/json');
        }
        const read = await readBody(req, MAX_BODY_BYTES);
        if (read === 'too_large') {
          return fail(413, 'payload_too_large', `request body is over ${MAX_BODY_BYTES} bytes`);
        }
        if (read.length > 0) {
          try {
            body = JSON.parse(read.toString('utf8'));
          } catch (err) {
            return fail(400, 'bad_json', `request body is not valid JSON: ${(err as Error).message}`);
          }
        }
      } else {
        drain(req);
      }

      const aborter = new AbortController();
      aborters.add(aborter);
      res.on('close', () => {
        aborter.abort();
        aborters.delete(aborter);
      });

      let result: RouteResponse;
      try {
        result = await match.route.handle({
          params: match.params,
          query,
          body,
          headers: req.headers,
          signal: aborter.signal,
        });
      } catch (err) {
        if (err instanceof HttpError) return fail(err.status, err.code, err.message);
        return fail(500, 'internal', (err as Error).message ?? String(err));
      }

      // The client may have gone while the handler ran. Its response has
      // already closed, so a stream opened now would never see a close event
      // and anything `start` registered (a watcher, a timer) would leak.
      if (aborter.signal.aborted || res.destroyed) return;

      if (result.kind === 'json') return sendJson(res, result.status, result.body);
      if (result.kind === 'text') {
        res.writeHead(result.status, { 'Content-Type': result.contentType });
        res.end(result.body);
        return;
      }
      const stream = openSse(res);
      streams.add(stream);
      stream.onClose(() => streams.delete(stream));
      try {
        await result.start(stream);
      } catch (err) {
        stream.send('error', { error: { code: 'internal', message: (err as Error).message } });
        stream.close();
      }
      return;
    }

    drain(req);
    if (req.method !== 'GET' && req.method !== 'HEAD') {
      res.setHeader('Allow', 'GET, HEAD');
      return fail(405, 'method_not_allowed', 'static files are GET only');
    }
    const file = resolveInside(uiDir, path);
    const type = file ? CONTENT_TYPES[extname(file).toLowerCase()] : undefined;
    if (!file || !type) return fail(404, 'not_found', 'not found');
    let content: Buffer;
    try {
      content = await readFile(file);
    } catch {
      return fail(404, 'not_found', 'not found');
    }
    res.writeHead(200, { 'Content-Type': type, 'Content-Length': content.length });
    res.end(req.method === 'HEAD' ? undefined : content);
  };

  // Node answers two kinds of request itself unless told not to: an HTTP/1.1
  // request without Host (400) and an Expect it does not support (417). Both
  // go through the panel's own checks instead, so they get its headers, its
  // 403 for a missing Host, and its JSON error.
  const server: Server = createServer({ requireHostHeader: false }, (req, res) => {
    handler(req, res).catch((err: Error) => {
      if (!res.headersSent) sendJson(res, 500, { error: { code: 'internal', message: err.message } });
      else res.destroy();
    });
  });
  server.on('checkExpectation', (req: IncomingMessage, res: ServerResponse) => {
    const fail = admit(req, res);
    if (!fail) return;
    fail(417, 'expectation_failed', `unsupported Expect header: ${String(req.headers.expect ?? '')}`);
  });

  let listening = false;

  return {
    listen() {
      return new Promise<number>((resolve, reject) => {
        const onError = (err: NodeJS.ErrnoException): void => {
          reject(err.code === 'EADDRINUSE' ? new PortInUseError(opts.port) : err);
        };
        server.once('error', onError);
        server.listen({ port: opts.port, host: LOOPBACK }, () => {
          server.off('error', onError);
          listening = true;
          port = (server.address() as AddressInfo).port;
          resolve(port);
        });
      });
    },
    async close() {
      for (const stream of [...streams]) stream.close();
      for (const aborter of [...aborters]) aborter.abort();
      for (const fn of cleanups.splice(0)) {
        try {
          await fn();
        } catch {
          // Shutting down: one cleanup failing must not strand the rest.
        }
      }
      if (!listening) return;
      listening = false;
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
        server.closeAllConnections();
      });
    },
    get url() {
      return `http://${LOOPBACK}:${port}/?token=${encodeURIComponent(token)}`;
    },
    get origin() {
      return `http://${LOOPBACK}:${port}`;
    },
    token,
    get port() {
      return port;
    },
    address() {
      const a = server.address();
      return a && typeof a === 'object' ? a : undefined;
    },
  };
}

function sendJson(res: ServerResponse, status: number, body: unknown): void {
  if (res.headersSent) {
    res.end();
    return;
  }
  const payload = JSON.stringify(body);
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(payload),
  });
  res.end(payload);
}

/** Discard a request body we are not going to read, so the socket stays usable. */
function drain(req: IncomingMessage): void {
  req.resume();
}

/**
 * Read a body up to `limit` bytes. Past the limit it stops keeping data but
 * reads to the end, so the 413 reaches the client instead of a reset socket.
 */
function readBody(req: IncomingMessage, limit: number): Promise<Buffer | 'too_large'> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];
    let size = 0;
    let tooLarge = false;
    req.on('data', (chunk: Buffer) => {
      if (tooLarge) return;
      size += chunk.length;
      if (size > limit) {
        tooLarge = true;
        chunks.length = 0;
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => resolve(tooLarge ? 'too_large' : Buffer.concat(chunks)));
    req.on('error', reject);
  });
}
