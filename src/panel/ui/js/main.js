// The token handshake: read the per-launch token from the URL once, keep it
// in memory only, take it out of the address bar, and send it as a header.
const params = new URLSearchParams(window.location.search);
const token = params.get('token') ?? '';
if (params.has('token')) {
  params.delete('token');
  const rest = params.toString();
  window.history.replaceState(null, '', `${window.location.pathname}${rest ? `?${rest}` : ''}${window.location.hash}`);
}

const status = document.getElementById('status');

async function ping() {
  if (!token) {
    status.textContent = 'No token. Open the URL that `kalfa panel` printed.';
    return;
  }
  try {
    const res = await fetch('/api/ping', { headers: { 'x-kalfa-token': token } });
    const body = await res.json().catch(() => ({}));
    if (res.status === 401) {
      status.textContent = 'The token is missing or stale. Open the URL that `kalfa panel` printed.';
      return;
    }
    if (!res.ok) {
      status.textContent = `The panel answered ${res.status}: ${body?.error?.message ?? 'unknown error'}`;
      return;
    }
    status.textContent = 'Connected.';
    document.getElementById('version').textContent = String(body.version);
    document.getElementById('cwd').textContent = String(body.cwd);
    document.getElementById('details').hidden = false;
  } catch (err) {
    status.textContent = `Cannot reach the panel: ${err instanceof Error ? err.message : String(err)}`;
  }
}

ping();
