// The shell's shared live state: one overview poll, one journal stream and the
// document list, owned here so every view and the run indicator read the same
// copy and the page holds at most one long-lived connection for the journal.

import { mergeEvents } from './lib/board.js';

export const OVERVIEW_POLL_MS = 3000;
const DOCS_EVERY = 5;
const STREAM_CLOSED = 2; // EventSource.CLOSED

export function createStore(api) {
  const listeners = new Set();
  const state = { overview: null, overviewError: null, events: [], journalProblem: null, docs: [], loaded: false };
  let timer = null;
  let source = null;
  let streamRun;
  let streamFallback = false;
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
  async function catchUp(fallback = false, connection) {
    const forRun = runId;
    const after = cursor;
    const path = `/api/journal?after=${after}`;
    const isCurrent = () => !stopped && forRun === runId && (!connection || connection === source);
    try {
      let res;
      if (forRun && !fallback) {
        try {
          res = await api.get(`${path}&runId=${encodeURIComponent(forRun)}`);
        } catch (err) {
          if (err.status !== 404 || !isCurrent()) return;
          fallback = true;
        }
      }
      res ??= await api.get(path);
      if (!isCurrent()) return;
      // The default GET reads whichever run is current on the server.
      if (fallback && res.runId !== forRun) return fallback;
      const events = (res.events ?? []).filter((entry) => !forRun || entry?.event?.runId === forRun);
      state.events = mergeEvents(state.events, events);
      cursor = Math.max(cursor, ...events.map((e) => (typeof e?.seq === 'number' ? e.seq : 0)));
      state.journalProblem = res.problem ?? null;
      emit();
    } catch {
      // The overview poll reports connection trouble.
    }
    return fallback;
  }

  async function loadDocs() {
    try {
      state.docs = (await api.get('/api/docs')).docs ?? [];
    } catch {
      // Keep the last list.
    }
  }

  /** One stream, replaced when its run or scope changes or it closes permanently. */
  function openStream(fallback) {
    if (source && streamRun === runId && streamFallback === fallback && source.readyState !== STREAM_CLOSED) return;
    source?.close();
    streamRun = runId;
    streamFallback = fallback;
    const forRun = runId;
    const connection = api.stream(
      forRun && !fallback ? `/api/journal/stream?runId=${encodeURIComponent(forRun)}` : '/api/journal/stream',
      {
        journal: (data) => {
          if (forRun !== runId || connection !== source) return;
          if (forRun && data?.event?.runId !== forRun) return;
          state.events = mergeEvents(state.events, [data]);
          emit();
        },
        // Every (re)connect: the stream sends only what is appended after it, so fetch what came before.
        open: () => {
          if (forRun === runId && connection === source) void catchUp(fallback, connection);
        },
        problem: (data) => {
          if (forRun !== runId || connection !== source) return;
          state.journalProblem = data?.problem ?? null;
          emit();
        },
      },
    );
    source = connection;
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
      const runChanged = nextRun !== runId;
      if (runChanged) {
        runId = nextRun;
        state.events = [];
        cursor = 0;
      }
      // Probe the scoped route on polls while falling back so a restored
      // directory puts both requests back on their named-run routes.
      const retryJournal = runChanged || !source || streamFallback || source.readyState === STREAM_CLOSED;
      const [fallback] = await Promise.all([
        retryJournal ? catchUp() : streamFallback,
        runChanged || polls % DOCS_EVERY === 0 ? loadDocs() : undefined,
      ]);
      polls += 1;
      state.loaded = true;
      if (!stopped) openStream(fallback ?? (!runChanged && streamFallback));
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
