// The Config view: the effective configuration grouped as agents, gates,
// policy, observability, notify, isolation and pricing; the raw kalfa.yaml
// under a disclosure; and the autonomy contract. Read-only.

import { h, mount } from '../dom.js';
import { kv, table, disclosure, emptyState, errorState, loadingState } from '../components.js';
import { isProblem } from '../lib/board.js';
import { formatCost } from '../lib/format.js';
import { routeHash } from '../lib/routes.js';
import { markdownView, plainText } from '../viewers.js';

const COST_KEYS = ['max_run_cost_usd', 'max_task_cost_usd', 'max_chain_cost_usd'];
const label = (key) => key.replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase());

/** A config value as text or a node: lists joined, objects as JSON, booleans as yes/no. */
function value(key, v) {
  if (v === undefined || v === null) return null;
  if (typeof v === 'boolean') return v ? 'yes' : 'no';
  if (typeof v === 'number') return /_usd$/.test(key) ? formatCost(v) : String(v);
  if (typeof v === 'string') return v === '' ? h('span', { class: 'muted' }, '(empty)') : h('span', { class: 'mono' }, v);
  if (Array.isArray(v)) return v.length === 0 ? h('span', { class: 'muted' }, 'none') : h('span', { class: 'mono' }, v.map((x) => (typeof x === 'object' ? JSON.stringify(x) : String(x))).join(', '));
  return h('span', { class: 'mono' }, JSON.stringify(v));
}

const kvOf = (obj, skip = []) => kv(Object.entries(obj ?? {}).filter(([k]) => !skip.includes(k)).map(([k, v]) => [label(k), value(k, v)]));

function section(title, ...body) {
  return h('section', { class: 'section config-section' }, h('h2', null, title), body);
}

export function render({ api }) {
  const el = h('div', { class: 'view view--config' });
  let alive = true;

  async function load() {
    mount(el, head(), loadingState('Reading kalfa.yaml'));
    let res;
    let contract = null;
    try {
      [res, contract] = await Promise.all([api.get('/api/config'), api.get('/api/contract').catch(() => null)]);
    } catch (err) {
      if (alive && err.status !== 401) mount(el, head(), errorState('Cannot read the config', `${err.message} Reload the page, or run Doctor for the config check.`));
      return;
    }
    if (!alive) return;
    const contractSection = contract?.text ? section('Autonomy contract', h('p', { class: 'muted' }, 'What every agent Kalfa starts is told about working unattended.'), disclosure('Read the contract', markdownView(contract.text))) : null;
    const raw = typeof res.raw === 'string' ? section('Raw kalfa.yaml', disclosure(h('span', { class: 'mono' }, res.path), plainText(res.raw))) : null;
    if (res.config === null) {
      mount(el, head(res.path), emptyState('No kalfa.yaml', 'Kalfa runs on its defaults until `kalfa init` writes a kalfa.yaml with your agents, gates and cost ceilings.', [h('a', { class: 'btn btn--primary', href: routeHash('commands', 'init') }, 'Run init')]), contractSection);
      return;
    }
    if (isProblem(res.config)) {
      mount(el, head(res.path), errorState('kalfa.yaml does not validate', `${res.config.problem} Run Doctor for the full report.`, [h('a', { class: 'btn', href: routeHash('doctor') }, 'Open Doctor')]), raw, contractSection);
      return;
    }
    const c = res.config;
    const agents = Object.entries(c.agents ?? {}).filter(([, a]) => a);
    const p = c.policy ?? {};
    const ceilings = COST_KEYS.map((k) => [label(k), p[k] === undefined ? h('span', { class: 'muted' }, 'no ceiling') : formatCost(p[k])]);
    mount(
      el,
      head(res.path),
      section('Agents', h('div', { class: 'config-grid' }, agents.map(([role, a]) => h('div', { class: 'config-block' }, h('h3', null, label(role)), kvOf(a))))),
      section(
        'Gates',
        c.gates?.length
          ? table([{ label: 'Gate' }, { label: 'Command', class: 'task-title' }, { label: 'Settings' }], c.gates.map((g) => ({ key: g.name, cells: [g.name, h('span', { class: 'mono' }, g.run), h('span', { class: 'muted' }, Object.entries(g).filter(([k]) => k !== 'name' && k !== 'run').map(([k, v]) => `${k.replace(/_/g, ' ')}: ${typeof v === 'object' ? JSON.stringify(v) : v}`).join(' · ') || '—')] })), { caption: 'Gates' })
          : h('p', { class: 'muted' }, 'No gates: nothing mechanical checks the builder’s work before review.'),
      ),
      section(
        'Policy',
        h('h3', null, 'Cost ceilings'),
        kv(ceilings),
        h('h3', null, 'Everything else'),
        kvOf(p, [...COST_KEYS, 'deny_commands']),
        Array.isArray(p.deny_commands) ? disclosure(`Denied commands · ${p.deny_commands.length}`, h('ul', { class: 'check-lines' }, p.deny_commands.map((d) => h('li', { class: 'mono' }, d)))) : null,
      ),
      section('Observability', kvOf(c.observability)),
      section('Notify', Object.keys(c.notify ?? {}).length ? kvOf(c.notify) : h('p', { class: 'muted' }, 'No notifications configured.')),
      section('Isolation', kvOf(c.isolation)),
      section(
        'Pricing',
        Object.keys(c.pricing ?? {}).length
          ? table([{ label: 'Model or provider' }, { label: 'Prices' }], Object.entries(c.pricing).map(([k, v]) => ({ cells: [h('span', { class: 'mono' }, k), value(k, v)] })), { caption: 'Pricing overrides' })
          : h('p', { class: 'muted' }, 'No overrides: Kalfa’s built-in prices apply.'),
      ),
      raw,
      contractSection,
    );
  }

  const head = (path) => h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Config'), h('p', { class: 'muted' }, 'The effective configuration, defaults filled in, as `kalfa run` would use it. Read-only: edit kalfa.yaml to change it.'), path ? h('span', { class: 'mono muted' }, path) : null));

  load();
  return {
    el,
    destroy() {
      alive = false;
    },
  };
}
