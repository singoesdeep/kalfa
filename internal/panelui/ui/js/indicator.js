// The shell's run indicator: the run's state from the store, its elapsed time
// ticking between polls, and the two ways contact with the server can be lost —
// a failed poll (the shown data is stale) and a refused token (disconnected).

import { h, icon, mount } from './dom.js';
import { runState } from './lib/board.js';
import { statusInfo } from './lib/status.js';
import { formatElapsed } from './lib/format.js';

export const INDICATOR_TICK_MS = 1000;

/**
 * `el` is the indicator link; `onRepo(repo)` gets the overview's repo when
 * there is one. Returns `{ draw(state), start(store), disconnect() }`.
 */
export function createIndicator(el, { onRepo } = {}) {
  let disconnected = false;
  let tick = null;
  let unsubscribe = null;

  function draw(state) {
    if (disconnected) return;
    const overview = state.overview;
    // A failed poll leaves the last overview in place, but it is no longer
    // known to be true: no "Live", no elapsed time moving from it.
    if (state.overviewError) {
      el.dataset.state = 'problem';
      el.dataset.stale = overview ? 'true' : 'false';
      const label = overview ? 'Connection lost' : 'Unreadable';
      mount(el, icon('failed'), h('span', null, label));
      el.setAttribute('aria-label', overview ? 'Run: connection lost. The panel is not answering; the run data shown is from the last successful poll.' : `Run: ${label}`);
      return;
    }
    delete el.dataset.stale;
    const s = runState(overview);
    const info = statusInfo(s);
    const runRec = overview?.run && typeof overview.run.problem !== 'string' ? overview.run : null;
    const time = s === 'live' && runRec ? formatElapsed(runRec.startedAt, Date.now()) : '';
    el.dataset.state = s;
    mount(el, icon(info.icon), h('span', null, s === 'none' ? 'No run' : info.label), time ? h('span', { class: 'run-indicator-time' }, time) : null);
    el.setAttribute('aria-label', `Run: ${info.label}${time ? `, ${time} elapsed` : ''}`);
    if (overview?.repo) onRepo?.(overview.repo);
  }

  return {
    draw,
    /** Follow the store, and move the elapsed time between its polls. */
    start(store) {
      unsubscribe = store.subscribe(draw);
      tick = setInterval(() => draw(store.state), INDICATOR_TICK_MS);
    },
    /** The token was refused: show it, and stop every later update from overwriting it. */
    disconnect() {
      disconnected = true;
      clearInterval(tick);
      tick = null;
      unsubscribe?.();
      unsubscribe = null;
      el.dataset.state = 'problem';
      delete el.dataset.stale;
      mount(el, icon('key'), h('span', null, 'Not connected'));
      el.setAttribute('aria-label', 'Run: not connected. The panel refused this page’s token.');
    },
  };
}
