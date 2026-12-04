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
  let streamRun;
  let runId;
  let polls = 0;
  let stopped = false;
  let inFlight = false;
  // Catch-up resumes from `cursor`: the last seq a catch-up response confirmed
  // the browser holds everything up to. A stream event never moves it, so an
  // event the stream delivered past a gap cannot make the next catch-up skip
  // the gap (ADR 0045).
  let cursor = 0;

  const emit = () => {
    for (const fn of [...listeners]) fn(state);
  };
  const runQuery = () => (runId ? `&runId=${encodeURIComponent(runId)}` : '');

  async function catchUp() {
    const forRun = runId;
    try {
      const after = runId === undefined ? 0 : cursor;
      const res = await api.get(`/api/journal?after=${after}${runQuery()}`);
      // The run changed while this was in flight: these events belong to the old one.
      if (forRun !== runId) return;
      const events = res.events ?? [];
      state.events = mergeEvents(state.events, events);
      cursor = Math.max(after, ...events.map((e) => (typeof e?.seq === 'number' ? e.seq : 0)));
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

  /** One stream, scoped to the displayed run, and reopened when that run changes. */
  function openStream() {
    if (source && streamRun === runId) return;
    source?.close();
    streamRun = runId;
    const forRun = runId;
    source = api.stream(
      runId ? `/api/journal/stream?runId=${encodeURIComponent(runId)}` : '/api/journal/stream',
      {
        journal: (data) => {
          if (forRun !== runId) return;
          if (runId && data?.event && data.event.runId !== runId) return;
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
        cursor = 0;
        await Promise.all([catchUp(), loadDocs()]);
      } else if (polls % DOCS_EVERY === 0) {
        await loadDocs();
      }
      polls += 1;
      state.loaded = true;
      if (!stopped) openStream();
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
