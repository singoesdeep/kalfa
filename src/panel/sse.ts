import type { ServerResponse } from 'node:http';

/**
 * Server-sent events: one open response the server writes `event:`/`data:`
 * frames to. A stream ends three ways — the handler closes it (a job's `exit`
 * event), the client goes away, or the panel shuts down — and every cleanup
 * registered with `onClose` runs exactly once, whichever came first. That is
 * what lets a route stop its file watcher or timer and the server's `close()`
 * resolve with nothing left running.
 */
export interface SseStream {
  /** Send one event. `data` is JSON-encoded unless it is already a string. */
  send(event: string, data: unknown, id?: string | number): void;
  /** A comment line — ignored by `EventSource`, used as a keep-alive. */
  comment(text?: string): void;
  /** Comment every `ms`, aborting if a comment pushes pending bytes over the optional limit. */
  keepAlive(ms: number, maxPendingBytes?: number): void;
  /** Run `fn` once when the stream closes, for any reason. */
  onClose(fn: () => void): void;
  /** End the stream from the server side. */
  close(): void;
  /**
   * Drop the connection at once, discarding frames still queued for the
   * client. For a client too slow to keep up: `close()` would keep its
   * backlog in memory until it read it.
   */
  abort(): void;
  /** Bytes written but not yet handed to the client's socket. */
  readonly pendingBytes: number;
  readonly closed: boolean;
}

export function openSse(res: ServerResponse, headers: Readonly<Record<string, string>> = {}): SseStream {
  res.writeHead(200, {
    ...headers,
    'Content-Type': 'text/event-stream; charset=utf-8',
    'Cache-Control': 'no-store',
    Connection: 'keep-alive',
  });
  // Flush the headers now, so the client's `open` fires before the first event.
  res.write(': open\n\n');

  const cleanups: Array<() => void> = [];
  let closed = false;

  const finish = (): void => {
    if (closed) return;
    closed = true;
    for (const fn of cleanups.splice(0)) {
      try {
        fn();
      } catch {
        // One failing cleanup must not stop the others.
      }
    }
    if (!res.writableEnded) res.end();
  };
  res.on('close', finish);

  const write = (text: string): void => {
    if (!closed) res.write(text);
  };
  const comment = (text = ''): void => write(`: ${text.replace(/[\r\n]/g, ' ')}\n\n`);
  const abort = (): void => {
    if (closed) return;
    res.destroy();
    finish();
  };

  return {
    send(event, data, id) {
      const payload = typeof data === 'string' ? data : JSON.stringify(data);
      let frame = '';
      if (id !== undefined) frame += `id: ${String(id).replace(/[\r\n]/g, '')}\n`;
      frame += `event: ${event.replace(/[\r\n]/g, '')}\n`;
      for (const line of payload.split(/\r\n|\r|\n/)) frame += `data: ${line}\n`;
      write(`${frame}\n`);
    },
    comment,
    keepAlive(ms, maxPendingBytes) {
      const timer = setInterval(() => {
        comment('keep-alive');
        if (maxPendingBytes !== undefined && res.writableLength > maxPendingBytes) abort();
      }, ms);
      timer.unref();
      cleanups.push(() => clearInterval(timer));
    },
    onClose(fn) {
      if (closed) fn();
      else cleanups.push(fn);
    },
    close: finish,
    abort,
    get pendingBytes() {
      return res.writableLength;
    },
    get closed() {
      return closed;
    },
  };
}
