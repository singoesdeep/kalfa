// The shell's shared live state: one overview poll, one journal stream and the
// document list, owned here so every view and the run indicator read the same
// copy and the page holds at most one long-lived connection for the journal.

import { mergeEvents } from './lib/board.js';

export const OVERVIEW_POLL_MS = 3000;
const DOCS_EVERY = 5;

export function createStore(api) {
  const listeners = new Set();
  const state = { overview: null, overviewError: null, events: [], journalProblem: null, docs: [], loaded: false };
  let timer = null;
  let source = null;
  let runId;
  let polls = 0;
  let stopped = false;
  let inFlight = false;

  const emit = () => {
    for (const fn of [...listeners]) fn(state);
  };
  const lastSeq = () => (state.events.length ? state.events[state.events.length - 1].seq : 0);

  async function catchUp() {
    try {
      const after = runId === undefined ? 0 : lastSeq();
      const res = await api.get(`/api/journal?after=${after}`);
      state.events = mergeEvents(state.events, res.events);
      state.journalProblem = res.problem ?? null;
      emit();
    } catch {
      // The overview poll reports connection trouble.
    }
  }

  async function loadDocs() {
    try {
      state.docs = (await api.get('/api/docs')).docs ?? [];
    } catch {
      // Keep the last list.
    }
  }

  function openStream() {
    if (source) return;
    source = api.stream(
      '/api/journal/stream',
      {
        journal: (data) => {
          state.events = mergeEvents(state.events, [data]);
          emit();
        },
        // Every (re)connect: the stream sends only what is appended after it, so fetch what came before.
        open: () => void catchUp(),
        problem: (data) => {
          state.journalProblem = data?.problem ?? null;
          emit();
        },
      },
      () => {
        // EventSource reconnects on its own; its `open` fetches what was missed.
      },
    );
  }

  async function poll() {
    if (stopped || inFlight) return;
    inFlight = true;
    try {
      const overview = await api.get('/api/overview');
      const run = overview.run && typeof overview.run.problem !== 'string' ? overview.run : null;
      const nextRun = run ? run.runId : null;
      state.overview = overview;
      state.overviewError = null;
      if (nextRun !== runId) {
        runId = nextRun;
        state.events = [];
        await Promise.all([catchUp(), loadDocs()]);
      } else if (polls % DOCS_EVERY === 0) {
        await loadDocs();
      }
      polls += 1;
      state.loaded = true;
      openStream();
    } catch (err) {
      state.overviewError = err;
      state.loaded = true;
    }
    inFlight = false;
    emit();
    clearTimeout(timer);
    if (!stopped) timer = setTimeout(poll, OVERVIEW_POLL_MS);
  }

  return {
    state,
    start() {
      stopped = false;
      void poll();
    },
    /** Poll now (after an action), instead of waiting for the next tick. */
    refresh() {
      clearTimeout(timer);
      void poll();
    },
    stop() {
      stopped = true;
      clearTimeout(timer);
      source?.close();
      source = null;
    },
    subscribe(fn) {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
  };
}
