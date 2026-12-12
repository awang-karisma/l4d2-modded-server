import { createSignal, onCleanup, onMount } from 'solid-js';
import { createStore, reconcile } from 'solid-js/store';

export function errorText(error) {
  if (error.name === 'TimeoutError') return 'The request timed out.';
  if (error instanceof TypeError) return 'The dashboard could not be reached.';
  return error.message || 'The request failed.';
}

export async function api(endpoint, body, method = 'POST') {
  const hasBody = body !== undefined;
  const response = await fetch(`/api/${endpoint}`, {
    credentials: 'same-origin',
    signal: AbortSignal.timeout(hasBody ? (endpoint.startsWith('config/') ? 45000 : endpoint.startsWith('plugin-build/') ? 75000 : 19000) : 6000),
    ...(hasBody ? { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {}),
  });
  if (response.status === 204) return;
  if (!response.ok) {
    const payload = await response.json().catch(() => null);
    const error = new Error(payload?.error || `HTTP ${response.status}`);
    error.diagnostics = payload?.diagnostics || '';
    error.status = response.status;
    throw error;
  }
  return response.json();
}

export function createPanel(view, { onUnauthorized, recheckAuth } = {}) {
  const [data, setData] = createStore({});
  const [errors, setErrors] = createStore({});
  const [loading, setLoading] = createStore({});
  const [busy, setBusy] = createSignal(false);
  const [commandExecuting, setCommandExecuting] = createSignal(false);
  const [consoleFilter, setConsoleFilter] = createSignal('');
  const [consoleAutoscroll, setConsoleAutoscroll] = createSignal(true);
  const [workshopConnection, setWorkshopConnection] = createSignal('connecting');
  const inflight = new Map();
  const latest = new Map();
  const running = () => !errors.status && data.status?.state === 'running';
  const setPayload = (endpoint, payload) => setData(endpoint, reconcile(payload));
  async function request(endpoint, body, method) {
    try {
      return await api(endpoint, body, method);
    } catch (error) {
      if (error?.status === 401) onUnauthorized?.();
      throw error;
    }
  }
  function load(endpoint, params) {
    const query = params ? new URLSearchParams(
      Object.entries(params).filter(([, value]) => value !== undefined && value !== null && value !== '')
    ).toString() : '';
    const target = query ? `${endpoint}?${query}` : endpoint;
    const active = inflight.get(endpoint);
    if (active && active.target === target) return active.promise;
    const seq = (latest.get(endpoint) || 0) + 1;
    latest.set(endpoint, seq);
    setLoading(endpoint, true);
    const promise = (async () => {
      try {
        const payload = await request(target);
        if (latest.get(endpoint) === seq) {
          setPayload(endpoint, payload);
          setErrors(endpoint, undefined);
        }
      } catch (error) {
        if (latest.get(endpoint) === seq) setErrors(endpoint, errorText(error));
      } finally {
        if (inflight.get(endpoint)?.promise === promise) inflight.delete(endpoint);
        if (latest.get(endpoint) === seq) setLoading(endpoint, false);
      }
    })();
    inflight.set(endpoint, { target, promise });
    return promise;
  }
  function refresh(endpoint, params) {
    const active = inflight.get(endpoint);
    return active ? active.promise.then(() => load(endpoint, params)) : load(endpoint, params);
  }
  async function action(endpoint, body, feedback, waiting, success, refreshEndpoints = []) {
    if (busy()) return;
    const focused = document.activeElement;
    const ledger = focused?.closest('.ledger');
    const focusScope = ledger?.closest('section') || ledger;
    setBusy(true); feedback(waiting, 'wait');
    try { await request(endpoint, body); feedback(success, ''); await Promise.all(refreshEndpoints.map(refresh)); }
    catch (error) { feedback(errorText(error), 'error'); if (endpoint === 'server') await refresh('status'); }
    finally {
      setBusy(false);
      if (document.activeElement === document.body && focused && !focused.closest('[hidden]')) {
        if (!focused.disabled && focused.isConnected) focused.focus();
        else if (focusScope) [...focusScope.querySelectorAll('button')].find(button => button.dataset.name === focused.dataset.name && button.dataset.kind === focused.dataset.kind)?.focus();
      }
    }
  }
  let eventsSource;
  let workshopSource;
  let lastStatusFingerprint;
  let seenWorkshopInstalls = new Set();
  function connect() {
    if (!eventsSource) {
      const source = eventsSource = new EventSource('/api/events');
      source.addEventListener('open', () => {
        setErrors('status', undefined);
        if (data.maps || view() === 'maps') refresh('maps');
        if (view() === 'server') refresh('server/stats');
      });
      source.addEventListener('error', () => { setErrors('status', 'Event stream disconnected. Reconnecting…'); recheckAuth?.(); });
      source.addEventListener('status', event => {
        const status = JSON.parse(event.data);
        const fingerprint = JSON.stringify([status?.state, status?.query_reachable, status?.map, status?.players, status?.humans, status?.bots, status?.connects, status?.map_changes]);
        setErrors('status', undefined); setPayload('status', status);
        if (view() === 'server' && fingerprint !== lastStatusFingerprint) load('server/stats');
        lastStatusFingerprint = fingerprint;
      });
      source.addEventListener('logs', event => {
        const payload = JSON.parse(event.data);
        setErrors('logs', undefined); setData('logs', { lines: Array.isArray(payload.lines) ? payload.lines : [] });
      });
      source.addEventListener('log', event => {
        const payload = JSON.parse(event.data);
        if (typeof payload.line !== 'string') return;
        setErrors('logs', undefined); setData('logs', { lines: [...(data.logs?.lines || []), payload.line].slice(-1000) });
      });
      source.addEventListener('mods', () => {
        load('mods');
        if (data.maps || view() === 'maps') refresh('maps');
        if (view() === 'server') refresh('server/stats');
      });
    }
    if (!workshopSource) {
      setWorkshopConnection('connecting');
      const source = workshopSource = new EventSource('/api/workshop/events');
      source.addEventListener('open', () => { setWorkshopConnection('connected'); seenWorkshopInstalls.clear(); });
      source.addEventListener('error', () => { setWorkshopConnection('reconnecting'); recheckAuth?.(); });
      source.addEventListener('snapshot', event => {
        try {
          const snapshot = JSON.parse(event.data);
          const installed = new Set();
          let changed = false;
          for (const job of snapshot.jobs) for (const item of job.items) if (item.status === 'installed') {
            const key = JSON.stringify([job.id, job.workshop_id, item.id]);
            installed.add(key); if (!seenWorkshopInstalls.has(key)) changed = true;
          }
          seenWorkshopInstalls = installed;
          setData('workshop', reconcile(snapshot)); setErrors('workshop', undefined);
          if (changed) refresh('mods');
        } catch { setErrors('workshop', 'Could not read a Workshop queue update.'); }
      });
    }
  }
  function disconnect() {
    eventsSource?.close(); eventsSource = undefined;
    workshopSource?.close(); workshopSource = undefined;
  }
  function handlePageShow(event) {
    if (!event.persisted) connect();
  }
  onMount(() => { connect(); window.addEventListener('pagehide', disconnect); window.addEventListener('pageshow', handlePageShow); });
  onCleanup(() => { disconnect(); window.removeEventListener('pagehide', disconnect); window.removeEventListener('pageshow', handlePageShow); });
  return { data, setPayload, errors, setErrors, loading, api: request, load, refresh, action, busy, setBusy, running, commandExecuting, setCommandExecuting, consoleFilter, setConsoleFilter, consoleAutoscroll, setConsoleAutoscroll, workshopConnection, clearLogs: () => setData('logs', { lines: [] }) };
}
