// fetch and EventSource wrappers: add the token, parse `{ error }` bodies,
// and tell the shell when the token is refused. Same origin only.

export class ApiError extends Error {
  constructor(status, code, message) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
  }
}

/**
 * `token` is the per-launch token, `header` the header it travels in, and
 * `onUnauthorized` is called once per 401 so the shell can show its state.
 */
export function createApi({ token, header, onUnauthorized }) {
  const send = async (method, path, body) => {
    const headers = { [header]: token };
    const init = { method, headers, cache: 'no-store' };
    if (body !== undefined) {
      headers['content-type'] = 'application/json';
      init.body = JSON.stringify(body);
    }
    try {
      return await fetch(path, init);
    } catch (err) {
      throw unreachable(err);
    }
  };
  const unreachable = (err) => new ApiError(0, 'unreachable', `The panel is not answering (${err instanceof Error ? err.message : String(err)}). Is \`kalfa panel\` still running?`);

  /** Throw what a refused request says; `data` is its parsed body, or null. */
  const refuse = (res, data) => {
    if (res.status === 401) {
      onUnauthorized?.();
      throw new ApiError(401, 'unauthorized', 'The token is missing or stale.');
    }
    if (!res.ok) {
      const error = data && data.error ? data.error : {};
      throw new ApiError(res.status, error.code ?? 'http_error', error.message ?? `The panel answered ${res.status}.`);
    }
  };
  const request = async (method, path, body) => {
    const res = await send(method, path, body);
    const data = await res.json().catch(() => null);
    refuse(res, data);
    return data;
  };

  return {
    get: (path) => request('GET', path),
    post: (path, body = {}) => request('POST', path, body),
    /** A file's bytes: `{ type, blob }`, `type` being the server's content type without its parameters. */
    async file(path) {
      const res = await send('GET', path);
      if (!res.ok) refuse(res, await res.json().catch(() => null));
      const type = (res.headers.get('content-type') ?? '').split(';')[0].trim().toLowerCase();
      try {
        return { type, blob: await res.blob() };
      } catch (err) {
        throw unreachable(err);
      }
    },
    /**
     * An SSE stream. `handlers` maps event names to `(data, messageEvent)`;
     * `onerror` gets connection errors. Returns the EventSource; call close().
     */
    stream(path, handlers, onerror) {
      const sep = path.includes('?') ? '&' : '?';
      const source = new EventSource(`${path}${sep}token=${encodeURIComponent(token)}`);
      for (const [name, fn] of Object.entries(handlers)) {
        source.addEventListener(name, (ev) => {
          let data = null;
          try {
            data = JSON.parse(ev.data);
          } catch {
            data = ev.data;
          }
          fn(data, ev);
        });
      }
      if (onerror) source.addEventListener('error', onerror);
      return source;
    },
  };
}
