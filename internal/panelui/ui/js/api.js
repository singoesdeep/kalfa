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
  const request = async (method, path, body) => {
    const headers = { [header]: token };
    const init = { method, headers, cache: 'no-store' };
    if (body !== undefined) {
      headers['content-type'] = 'application/json';
      init.body = JSON.stringify(body);
    }
    let res;
    try {
      res = await fetch(path, init);
    } catch (err) {
      throw new ApiError(0, 'unreachable', `The panel is not answering (${err instanceof Error ? err.message : String(err)}). Is \`kalfa panel\` still running?`);
    }
    const data = await res.json().catch(() => null);
    if (res.status === 401) {
      onUnauthorized?.();
      throw new ApiError(401, 'unauthorized', 'The token is missing or stale.');
    }
    if (!res.ok) {
      const error = data && data.error ? data.error : {};
      throw new ApiError(res.status, error.code ?? 'http_error', error.message ?? `The panel answered ${res.status}.`);
    }
    return data;
  };

  return {
    get: (path) => request('GET', path),
    post: (path, body = {}) => request('POST', path, body),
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
