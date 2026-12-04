// Entry: the token handshake, the shell, the hash router and the theme.

import { createApi } from './api.js';
import { h, icon, mount } from './dom.js';
import { createStore } from './store.js';
import { errorState, stateBox } from './components.js';
import { VIEWS, parseRoute, routeHash } from './lib/routes.js';
import { runState } from './lib/board.js';
import { statusInfo } from './lib/status.js';
import { formatElapsed } from './lib/format.js';
import * as run from './views/run.js';
import * as commands from './views/commands.js';
import * as history from './views/history.js';
import * as plan from './views/plan.js';
import * as findings from './views/findings.js';
import * as documents from './views/documents.js';
import * as doctor from './views/doctor.js';
import * as config from './views/config.js';

const MODULES = { run, commands, history, plan, findings, documents, doctor, config };

// The token handshake: read the per-launch token from the URL once, keep it
// in memory only, take it out of the address bar, and send it as a header.
const params = new URLSearchParams(window.location.search);
const token = params.get('token') ?? '';
if (params.has('token')) {
  params.delete('token');
  const rest = params.toString();
  window.history.replaceState(null, '', `${window.location.pathname}${rest ? `?${rest}` : ''}${window.location.hash}`);
}

const root = document.getElementById('app');
let unauthorized = false;
const api = createApi({ token, header: 'x-kalfa-token', onUnauthorized: () => showUnauthorized() });
const store = createStore(api);

// Theme: follows the system unless the switch overrides it for this session.
const THEMES = ['auto', 'light', 'dark'];
const THEME_KEY = 'kalfa-panel-theme';
let theme = THEMES.includes(sessionStorage.getItem(THEME_KEY)) ? sessionStorage.getItem(THEME_KEY) : 'auto';
const applyTheme = () => {
  if (theme === 'auto') delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = theme;
};
applyTheme();

const navLinks = new Map();
const main = h('main', { class: 'main', id: 'main', tabindex: '-1' });
const repoName = h('span', null, '');
const repoBranch = h('span', { class: 'mono' }, '');
const indicator = h('a', { class: 'run-indicator', href: routeHash('run'), dataset: { state: 'none' } });
const themeButton = h('button', { type: 'button', class: 'btn btn--small theme-switch', onclick: cycleTheme });
const menu = h(
  'details',
  { class: 'rail-menu', open: true },
  h('summary', null, icon('menu'), 'Views'),
  h(
    'ul',
    { class: 'nav', role: 'list' },
    VIEWS.map((v) => {
      const link = h('a', { class: 'nav-link', href: routeHash(v.id) }, v.label);
      navLinks.set(v.id, link);
      return h('li', null, link);
    }),
  ),
);

function cycleTheme() {
  theme = THEMES[(THEMES.indexOf(theme) + 1) % THEMES.length];
  sessionStorage.setItem(THEME_KEY, theme);
  applyTheme();
  drawThemeButton();
}

function drawThemeButton() {
  const label = { auto: 'Theme: system', light: 'Theme: light', dark: 'Theme: dark' }[theme];
  mount(themeButton, icon(theme === 'auto' ? 'auto' : theme === 'light' ? 'sun' : 'moon'), label);
  themeButton.setAttribute('aria-label', `${label}. Switch theme`);
}

function drawIndicator(state) {
  const overview = state.overview;
  const s = state.overviewError && !overview ? 'problem' : runState(overview);
  const info = s === 'problem' ? { label: 'Unreadable', icon: 'failed' } : statusInfo(s);
  const runRec = overview?.run && typeof overview.run.problem !== 'string' ? overview.run : null;
  const time = s === 'live' && runRec ? formatElapsed(runRec.startedAt, Date.now()) : '';
  indicator.dataset.state = s;
  mount(indicator, icon(info.icon), h('span', null, s === 'none' ? 'No run' : info.label), time ? h('span', { class: 'run-indicator-time' }, time) : null);
  indicator.setAttribute('aria-label', `Run: ${info.label}${time ? `, ${time} elapsed` : ''}`);
  const repo = overview?.repo;
  if (repo) {
    repoName.textContent = repo.name ?? '';
    repoBranch.textContent = repo.branch ?? '';
  }
}

function buildShell() {
  const rail = h(
    'nav',
    { class: 'rail', 'aria-label': 'Kalfa panel' },
    h('div', { class: 'brand' }, h('span', { class: 'brand-name' }, 'Kalfa'), h('span', { class: 'brand-repo' }, repoName, repoBranch)),
    indicator,
    menu,
    h('div', { class: 'rail-foot' }, themeButton),
  );
  mount(root, h('div', { class: 'app' }, rail, main));
  drawThemeButton();
  // Wide screens show the views in the rail; narrow ones fold them into the menu.
  const wide = window.matchMedia('(min-width: 48.0625em)');
  const syncMenu = () => {
    menu.open = wide.matches;
  };
  wide.addEventListener('change', syncMenu);
  syncMenu();
}

let current = null;

function route() {
  if (unauthorized) return;
  const { view, segments } = parseRoute(window.location.hash);
  for (const [id, link] of navLinks) {
    if (id === view) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  if (!window.matchMedia('(min-width: 48.0625em)').matches) menu.open = false;
  if (current && current.view === view && current.instance.update) {
    current.instance.update(segments);
    return;
  }
  current?.instance.destroy?.();
  const label = VIEWS.find((v) => v.id === view)?.label ?? view;
  document.title = `${label} · Kalfa`;
  const instance = MODULES[view].render({ api, store, segments, navigate: (hash) => (window.location.hash = hash) });
  current = { view, instance };
  mount(main, instance.el);
}

function showUnauthorized() {
  if (unauthorized) return;
  unauthorized = true;
  store.stop();
  current?.instance.destroy?.();
  current = null;
  indicator.dataset.state = 'problem';
  mount(indicator, icon('key'), h('span', null, 'Not connected'));
  mount(
    main,
    h(
      'div',
      { class: 'gate' },
      stateBox(
        'unauthorized',
        token ? 'This page’s token is stale' : 'This page has no token',
        'The panel only answers a page opened from the URL `kalfa panel` printed when it started, and each start makes a new token. Open that URL again — or restart `kalfa panel` in the repository and open the new one.',
      ),
    ),
  );
}

async function start() {
  buildShell();
  if (!token) {
    showUnauthorized();
    return;
  }
  try {
    await api.get('/api/ping');
  } catch (err) {
    if (err.status === 401) return;
    mount(main, h('div', { class: 'gate' }, errorState('Cannot reach the panel', `${err.message} Restart \`kalfa panel\` and open the URL it prints.`)));
    return;
  }
  store.subscribe(drawIndicator);
  // The elapsed time on the indicator moves between polls.
  setInterval(() => drawIndicator(store.state), 1000);
  store.start();
  window.addEventListener('hashchange', route);
  route();
}

start();
