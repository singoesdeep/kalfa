// The Commands view: every catalog command as a form, the command line it
// builds, and the console. Rendered from `GET /api/commands`: nothing here
// knows any command by name.

import { h, icon, mount, clear } from '../dom.js';
import { badge, button, table, tableRow, emptyState, errorState, loadingState, notice, confirmAction, createConsoleBody } from '../components.js';
import { buildFormModel, collectValues, commandLine, isDangerous, emptyRaw } from '../lib/commandline.js';
import { jobStatus } from '../lib/status.js';
import { stripAnsi } from '../lib/ansi.js';
import { formatDuration, formatElapsed, formatTime } from '../lib/format.js';
import { jobHash, routeHash } from '../lib/routes.js';

const JOBS_POLL_MS = 2000;
const JOB_COLUMNS = [{ label: 'Job' }, { label: 'Command' }, { label: 'Status' }, { label: 'Started' }, { label: 'Took', num: true }];

export function render({ api, store, segments, navigate }) {
  const el = h('div', { class: 'view view--commands' });
  let forms = [];
  let formId = null;
  let raw = {};
  let jobs = [];
  let jobId = null;
  let job = null;
  let source = null;
  let wrap = false;
  let pollTimer = null;
  let destroyed = false;
  // The latest route: `update()` may arrive before the catalog does, and the
  // catalog applies whichever route is current when it lands.
  let route = segments;
  let ready = false;

  const listEl = h('ul', { class: 'command-list', 'aria-label': 'Commands' });
  const formEl = h('section', { class: 'command-form', 'aria-labelledby': 'form-head' });
  const consoleEl = h('section', { class: 'console', 'aria-label': 'Console' });
  const jobsTable = table(JOB_COLUMNS, []);
  const jobsBody = jobsTable.querySelector('tbody');
  const jobsEmpty = h('p', { class: 'muted' }, 'No jobs yet. Jobs started here are kept until the panel stops.');
  const jobsEl = h(
    'section',
    { class: 'section job-list', 'aria-labelledby': 'jobs-head' },
    h('div', { class: 'section-head' }, h('h2', { id: 'jobs-head' }, 'Jobs'), h('span', { class: 'muted' }, 'This panel session only')),
    jobsTable,
    jobsEmpty,
  );
  jobsTable.hidden = true;
  const body = createConsoleBody();

  function applySegments(segs) {
    if (segs[0] === 'job' && segs[1]) selectJob(segs[1]);
    else if (segs[0] && forms.some((f) => f.id === segs[0])) selectForm(segs[0]);
  }

  async function load() {
    mount(el, loadingState('Loading the command catalog'));
    try {
      const catalog = await api.get('/api/commands');
      forms = buildFormModel(catalog);
    } catch (err) {
      if (err.status !== 401) mount(el, errorState('Cannot load the commands', `${err.message} Reload the page to try again.`));
      return;
    }
    if (destroyed) return;
    if (forms.length === 0) {
      mount(el, emptyState('No commands offered', 'The panel’s catalog is empty, so there is nothing to run from here. Use the kalfa CLI in a terminal.'));
      return;
    }
    mount(
      el,
      h('header', { class: 'view-head' }, h('div', { class: 'view-title' }, h('h1', null, 'Commands'), h('p', { class: 'muted' }, 'Every kalfa command, with its options. The command line below each form is exactly what runs.'))),
      h('div', { class: 'commands-work' }, h('nav', { 'aria-label': 'Commands' }, listEl), formEl, h('div', { class: 'console-side' }, consoleEl, jobsEl)),
    );
    selectForm(forms[0].id, true);
    drawConsole();
    ready = true;
    applySegments(route);
    await pollJobs();
  }

  function drawList() {
    mount(
      listEl,
      forms.map((f) =>
        h(
          'li',
          null,
          h(
            'button',
            { type: 'button', class: 'command-pick', 'aria-current': String(f.id === formId), onclick: () => navigate(routeHash('commands', f.id)) },
            f.path.join(' '),
            f.dangerous ? icon('needs-you', 'Asks for confirmation') : null,
          ),
        ),
      ),
    );
  }

  function selectForm(id, quiet) {
    if (formId === id && !quiet) return;
    formId = id;
    const form = forms.find((f) => f.id === id);
    raw = emptyRaw(form);
    drawList();
    drawForm();
  }

  function drawForm() {
    const form = forms.find((f) => f.id === formId);
    const line = h('code', { class: 'command-line', 'aria-live': 'polite' });
    const errorsEl = h('div', { 'aria-live': 'polite' });
    const run = button('Run', { variant: 'primary', icon: 'play', type: 'submit' });

    const update = () => {
      const { values, errors } = collectValues(form, raw);
      // A number input holding text it cannot parse (`1e`, `-`) reports an
      // empty `.value` and sets `validity.badInput`. The form has native
      // validation off, so the empty string would read as an omitted option
      // and the command would run without it: refuse it here instead.
      for (const f of form.fields) {
        if (f.kind !== 'number') continue;
        const input = formEl.querySelector(`[name="${f.id}"]`);
        if (!input?.validity?.badInput) continue;
        delete values[f.id];
        errors[f.id] ??= f.fractional ? 'a finite number' : 'a whole number';
      }
      line.textContent = commandLine(form, values);
      const danger = isDangerous(form, values);
      clear(run);
      run.append(icon(danger ? 'needs-you' : 'play'), danger ? 'Run…' : 'Run');
      run.className = `btn ${danger ? 'btn--danger' : 'btn--primary'}`;
      for (const f of form.fields) {
        const input = formEl.querySelector(`[name="${f.id}"]`);
        const err = formEl.querySelector(`[data-error-for="${f.id}"]`);
        if (input) input.setAttribute('aria-invalid', String(Boolean(errors[f.id])));
        if (err) err.textContent = errors[f.id] ? `Must be ${errors[f.id]}.` : '';
      }
      return { values, errors, danger };
    };

    const control = (f) => {
      const id = `opt-${form.id}-${f.id}`;
      const onInput = (ev) => {
        raw[f.id] = f.kind === 'boolean' ? ev.target.checked : ev.target.value;
        update();
      };
      const help = [f.help, f.default !== undefined && f.kind !== 'boolean' ? `Default: ${f.default}.` : null, f.dangerous ? 'Asks for confirmation.' : null].filter(Boolean).join(' ');
      if (f.kind === 'boolean') {
        return h(
          'div',
          { class: 'field' },
          h('label', { class: 'check', for: id }, h('input', { type: 'checkbox', id, name: f.id, checked: raw[f.id], onchange: onInput }), h('span', null, h('code', { class: 'field-label' }, f.label), h('span', { class: 'field-help' }, ` — ${help}`))),
        );
      }
      let input;
      if (f.kind === 'enum') {
        input = h('select', { class: 'select', id, name: f.id, onchange: onInput }, h('option', { value: '' }, 'default'), f.choices.map((c) => h('option', { value: c }, c)));
      } else if (f.kind === 'text') {
        input = h('textarea', { class: 'textarea', id, name: f.id, rows: '3', required: f.required, oninput: onInput, placeholder: f.help });
      } else {
        input = h('input', {
          class: 'input',
          id,
          name: f.id,
          type: f.kind === 'number' ? 'number' : 'text',
          inputmode: f.kind === 'number' ? (f.fractional ? 'decimal' : 'numeric') : null,
          min: f.min,
          max: f.max,
          step: f.kind === 'number' ? (f.fractional ? 'any' : '1') : null,
          placeholder: f.default !== undefined ? String(f.default) : '',
          spellcheck: 'false',
          autocomplete: 'off',
          oninput: onInput,
        });
      }
      return h(
        'div',
        { class: 'field' },
        h('label', { class: 'field-label', for: id }, f.argument ? `${f.label}${f.required ? '' : ' (optional)'}` : h('code', null, f.label)),
        input,
        h('span', { class: 'field-help' }, help),
        h('span', { class: 'field-error', dataset: { errorFor: f.id } }),
      );
    };

    const submit = async (ev) => {
      ev.preventDefault();
      const { values, errors, danger } = update();
      if (Object.keys(errors).length) return;
      if (danger) {
        const ok = await confirmAction({
          title: `Run kalfa ${form.path.join(' ')}`,
          command: commandLine(form, values),
          lines: [form.description, 'This command changes or stops something that cannot simply be undone from the panel. Read the command line above before you confirm.'],
          confirmLabel: 'Run it',
        });
        if (!ok) return;
      }
      mount(errorsEl);
      try {
        const res = await api.post('/api/jobs', { command: form.id, values, ...(danger ? { confirm: true } : {}) });
        // A poll that already listed the job placed it in server order; moving
        // it to the front would make the next poll move a surviving row (and
        // drop focus from its link) to restore that order.
        if (!jobs.some((j) => j.id === res.job.id)) jobs = [res.job, ...jobs];
        navigate(jobHash(res.job.id));
        store.refresh();
      } catch (err) {
        if (err.status !== 401) mount(errorsEl, notice(err.message, 'error'));
      }
    };

    mount(
      formEl,
      h('div', { class: 'section' }, h('h2', { id: 'form-head', class: 'mono' }, `kalfa ${form.path.join(' ')}`), h('p', null, form.description)),
      h(
        'form',
        { class: 'command-fields', onsubmit: submit, novalidate: true },
        form.fields.length ? form.fields.map(control) : h('p', { class: 'muted' }, 'This command takes no options.'),
        h('div', { class: 'field' }, h('span', { class: 'field-label' }, 'Will run'), line),
        errorsEl,
        h('div', { class: 'btn-row' }, run),
      ),
    );
    update();
  }

  // Console and jobs.

  function selectJob(id) {
    if (jobId === id && source) return;
    source?.close();
    source = null;
    jobId = id;
    job = jobs.find((j) => j.id === id) ?? null;
    body.reset();
    drawConsole();
    drawJobs();
    source = api.stream(
      `/api/jobs/${encodeURIComponent(id)}/stream`,
      {
        output: (chunk) => body.chunk(chunk),
        truncated: (d) => body.note(`Earlier output was dropped (${d.droppedChunks} chunks): the panel keeps the last 4 MB of a job.`),
        exit: (view) => {
          source?.close();
          source = null;
          job = view;
          jobs = jobs.map((j) => (j.id === view.id ? view : j));
          drawConsole();
          drawJobs();
          store.refresh();
        },
      },
      () => {
        if (source && source.readyState === 2) {
          source = null;
          body.note('The output stream closed. Select the job again to reload it.');
        }
      },
    );
  }

  // The console's parts stay mounted while a job is shown, so a poll that
  // changes the job's metadata redraws the bar only: the output and a
  // partly typed answer are left alone.
  const bar = h('div', { class: 'console-bar' });
  const inputSlot = h('div');
  let shellShown = false;
  let inputFor = null;

  function drawConsole() {
    if (!jobId) {
      shellShown = false;
      inputFor = null;
      mount(consoleEl, h('div', { class: 'console-bar' }, h('h2', { class: 'console-title' }, 'Console')), h('div', { class: 'console-body' }, h('span', { class: 'console-line console-line--note' }, 'Run a command and its output streams here, as it happens.')));
      return;
    }
    const running = job?.status === 'running';
    const status = jobStatus(job);
    const meta = job
      ? [
          job.exitCode !== null && job.exitCode !== undefined ? `exit ${job.exitCode}` : job.signal ? `signal ${job.signal}` : null,
          job.endedAt ? formatDuration(Date.parse(job.endedAt) - Date.parse(job.startedAt)) : formatElapsed(job.startedAt, Date.now()),
          job.detached ? 'detached: survives the panel' : null,
        ].filter(Boolean).join(' · ')
      : '';
    const copy = button('Copy', {
      small: true,
      icon: 'copy',
      variant: 'quiet',
      onClick: async () => {
        try {
          await navigator.clipboard.writeText(stripAnsi(body.text()));
          copy.lastChild.textContent = 'Copied';
        } catch {
          copy.lastChild.textContent = 'Copy failed';
        }
        setTimeout(() => (copy.lastChild.textContent = 'Copy'), 1500);
      },
    });
    const wrapBtn = button('Wrap', {
      small: true,
      icon: 'wrap',
      variant: 'quiet',
      pressed: wrap,
      onClick: () => {
        wrap = !wrap;
        body.setWrap(wrap);
        wrapBtn.setAttribute('aria-pressed', String(wrap));
      },
    });
    const cancel = running
      ? button('Cancel', {
          small: true,
          icon: 'stop',
          onClick: async () => {
            try {
              await api.post(`/api/jobs/${encodeURIComponent(jobId)}/cancel`, {});
            } catch (err) {
              body.note(err.message);
            }
          },
        })
      : null;
    const wantsInput = Boolean(running && job?.acceptsInput);
    const inputRow =
      wantsInput && inputFor !== jobId
        ? (() => {
            const field = h('input', { class: 'input', type: 'text', 'aria-label': 'Answer for the job', placeholder: 'Type an answer and press Enter', autocomplete: 'off' });
            const send = async (ev) => {
              ev.preventDefault();
              try {
                await api.post(`/api/jobs/${encodeURIComponent(jobId)}/input`, { text: field.value });
                field.value = '';
              } catch (err) {
                body.note(err.message);
              }
            };
            return h('form', { class: 'console-input', onsubmit: send }, field, button('Send', { small: true, icon: 'send', type: 'submit' }));
          })()
        : null;
    mount(
      bar,
      h('h2', { class: 'console-title mono' }, job ? `kalfa ${job.argv.join(' ')}` : `Job ${jobId}`),
      job ? badge(status) : null,
      h('span', { class: 'console-meta' }, meta),
      cancel,
      copy,
      wrapBtn,
    );
    if (!shellShown) {
      mount(consoleEl, bar, body.el, inputSlot);
      shellShown = true;
    }
    if (inputRow) {
      mount(inputSlot, inputRow);
      inputFor = jobId;
    } else if (!wantsInput) {
      mount(inputSlot);
      inputFor = null;
    }
    body.setWrap(wrap);
  }

  const jobRows = new Map();

  const tookText = (j) => (j.endedAt ? formatDuration(Date.parse(j.endedAt) - Date.parse(j.startedAt)) : formatElapsed(j.startedAt, Date.now()));

  function drawJobs() {
    const ids = new Set(jobs.map((j) => j.id));
    for (const [id, row] of jobRows) {
      if (!ids.has(id)) {
        row.el.remove();
        jobRows.delete(id);
      }
    }

    // The API keeps surviving jobs in start order. Inserting new rows before
    // the next survivor leaves its link mounted and preserves keyboard focus.
    let before = jobsBody.firstChild;
    for (const j of jobs) {
      const status = jobStatus(j);
      const selected = j.id === jobId;
      const argv = j.argv.join(' ');
      const took = tookText(j);
      let row = jobRows.get(j.id);
      if (!row) {
        const argvEl = h('span', { class: 'mono' }, argv);
        const statusEl = h('span', null, badge(status));
        const startedEl = h('span', null, formatTime(j.startedAt, Date.now()));
        const tookEl = h('span', null, took);
        const href = jobHash(j.id);
        const el = tableRow(JOB_COLUMNS, {
          key: j.id,
          selected,
          onSelect: () => navigate(href),
          cells: [h('a', { href, class: 'mono' }, `#${j.id}`), argvEl, statusEl, startedEl, tookEl],
        });
        row = { el, argvEl, statusEl, startedEl, tookEl, status, startedAt: j.startedAt };
        jobRows.set(j.id, row);
      } else {
        if (row.status !== status) {
          row.status = status;
          mount(row.statusEl, badge(status));
        }
        if (row.startedAt !== j.startedAt) {
          row.startedAt = j.startedAt;
          row.startedEl.textContent = formatTime(j.startedAt, Date.now());
        }
        if (row.argvEl.textContent !== argv) row.argvEl.textContent = argv;
        if (row.tookEl.textContent !== took) row.tookEl.textContent = took;
        const ariaSelected = String(selected);
        if (row.el.getAttribute('aria-selected') !== ariaSelected) row.el.setAttribute('aria-selected', ariaSelected);
      }
      if (row.el === before) before = before.nextSibling;
      else jobsBody.insertBefore(row.el, before);
    }
    jobsTable.hidden = jobs.length === 0;
    jobsEmpty.hidden = jobs.length !== 0;
  }

  async function pollJobs() {
    if (destroyed) return;
    try {
      jobs = ((await api.get('/api/jobs')).jobs ?? []).slice().reverse();
      if (jobId) {
        const fresh = jobs.find((j) => j.id === jobId);
        const changed = fresh && JSON.stringify(fresh) !== JSON.stringify(job && { ...job, output: undefined });
        if (fresh) job = fresh;
        if (changed) drawConsole();
      }
      drawJobs();
    } catch {
      // The shell shows connection trouble.
    }
    if (!destroyed) pollTimer = setTimeout(pollJobs, JOBS_POLL_MS);
  }

  load();

  return {
    el,
    update(segs) {
      route = segs;
      if (ready) applySegments(segs);
    },
    destroy() {
      destroyed = true;
      clearTimeout(pollTimer);
      source?.close();
    },
  };
}
