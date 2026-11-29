import { createSignal, onCleanup, onMount } from 'solid-js';
import { createStore, reconcile } from 'solid-js/store';

export function errorText(error) {
  if (error.name === 'TimeoutError') return 'The request timed out.';
  if (error instanceof TypeError) return 'The dashboard could not be reached.';
  return error.message || 'The request failed.';
}

export async function api(endpoint, body) {
  const post = body !== undefined;
  const response = await fetch(`/api/${endpoint}`, {
    credentials: 'same-origin',
    signal: AbortSignal.timeout(post ? (endpoint.startsWith('config/') ? 45000 : 19000) : 6000),
    ...(post ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {}),
  });
  if (response.status === 204) return;
  if (response.status === 401) throw new Error('Sign in as admin by reloading the dashboard.');
  if (!response.ok) {
    const payload = await response.json().catch(() => null);
    const error = new Error(payload?.error || `HTTP ${response.status}`);
    error.status = response.status;
    throw error;
  }
  return response.json();
}

export function createPanel(view) {
  const [data, setData] = createStore({});
  const [errors, setErrors] = createStore({});
  const [loading, setLoading] = createStore({});
  const [busy, setBusy] = createSignal(false);
  const [commandExecuting, setCommandExecuting] = createSignal(false);
  const [consoleFilter, setConsoleFilter] = createSignal('');
  const [consoleAutoscroll, setConsoleAutoscroll] = createSignal(true);
  const [workshopConnection, setWorkshopConnection] = createSignal('connecting');
  const inflight = new Map();
  const running = () => !errors.status && data.status?.state === 'running';
  const setPayload = (endpoint, payload) => setData(endpoint, reconcile(payload));
  function load(endpoint) {
    if (inflight.has(endpoint)) return inflight.get(endpoint);
    setLoading(endpoint, true);
    const request = (async () => {
      try { setPayload(endpoint, await api(endpoint)); setErrors(endpoint, undefined); }
      catch (error) { setErrors(endpoint, errorText(error)); }
      finally { inflight.delete(endpoint); setLoading(endpoint, false); }
    })();
    inflight.set(endpoint, request);
    return request;
  }
  function refresh(endpoint) {
    const request = inflight.get(endpoint);
    return request ? request.then(() => load(endpoint)) : load(endpoint);
  }
  async function action(endpoint, body, feedback, waiting, success, refreshEndpoints = []) {
    if (busy()) return;
    const focused = document.activeElement;
    const ledger = focused?.closest('.ledger');
    const focusScope = ledger?.closest('section') || ledger;
    setBusy(true); feedback(waiting, 'wait');
    try { await api(endpoint, body); feedback(success, ''); await Promise.all(refreshEndpoints.map(refresh)); }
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
      source.addEventListener('error', () => setErrors('status', 'Event stream disconnected. Reconnecting…'));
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
      source.addEventListener('error', () => setWorkshopConnection('reconnecting'));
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
  onMount(() => { connect(); window.addEventListener('pagehide', disconnect); window.addEventListener('pageshow', connect); });
  onCleanup(() => { disconnect(); window.removeEventListener('pagehide', disconnect); window.removeEventListener('pageshow', connect); });
  return { data, setPayload, errors, setErrors, loading, api, load, refresh, action, busy, setBusy, running, commandExecuting, setCommandExecuting, consoleFilter, setConsoleFilter, consoleAutoscroll, setConsoleAutoscroll, workshopConnection, clearLogs: () => setData('logs', { lines: [] }) };
}
