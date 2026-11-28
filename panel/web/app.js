'use strict';

const byId = id => document.getElementById(id);
const nav = [...document.querySelectorAll('[data-view]')];
const sections = ['server', 'maps', 'mods', 'rankings'];
const inflight = new Map();
const data = {};
const errors = {};
const number = new Intl.NumberFormat();
const ledgerIndex = n => String(n).padStart(2, '0');
let view;
let busy = false;
let workshopSubmitting = false;
let renderedWorkshop;
let renderedMaps = '';
let renderedMods;
let renderedRankings;
let renderedLogs = '';

function node(tag, value, className) {
  const el = document.createElement(tag);
  if (value !== undefined) el.textContent = value;
  if (className) el.className = className;
  return el;
}

function text(id, value) {
  const el = byId(id);
  if (el.textContent !== value) el.textContent = value;
}

function message(id, value, tone = '') {
  const el = byId(id);
  el.hidden = !value;
  if (el.dataset.tone !== tone) el.dataset.tone = tone;
  text(id, value);
}

async function api(endpoint, body) {
  const post = body !== undefined;
  const response = await fetch(`/api/${endpoint}`, {
    credentials: 'same-origin',
    signal: AbortSignal.timeout(post ? 19000 : 6000),
    ...(post ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {})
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

function errorText(error) {
  if (error.name === 'TimeoutError') return 'The request timed out.';
  if (error instanceof TypeError) return 'The dashboard could not be reached.';
  return error.message || 'The request failed.';
}

function load(endpoint) {
  if (inflight.has(endpoint)) return inflight.get(endpoint);
  const loading = (async () => {
    try {
      data[endpoint] = await api(endpoint);
      delete errors[endpoint];
    } catch (error) {
      errors[endpoint] = errorText(error);
    } finally {
      inflight.delete(endpoint);
      render[endpoint]();
      updateButtons();
    }
  })();
  inflight.set(endpoint, loading);
  updateButtons();
  return loading;
}

function refresh(endpoint) {
  const request = inflight.get(endpoint);
  return request ? request.then(() => load(endpoint)) : load(endpoint);
}

function showView() {
  if (location.hash === '#workspace' && view) return;
  const fragment = location.hash.slice(1);
  const target = sections.includes(fragment) ? fragment : 'server';
  if (target === view) return;
  view = target;
  for (const id of sections) byId(`view-${id}`).hidden = id !== view;
  for (const link of nav) {
    if (link.dataset.view === view) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  document.title = `${view[0].toUpperCase()}${view.slice(1)} / Field Ledger`;
  load(view === 'server' ? 'logs' : view);
  if (view === 'maps') load('workshop');
}

function uptime(seconds) {
  const parts = [];
  const days = Math.floor(seconds / 86400);
  if (days) parts.push(`${days}d`);
  const hours = Math.floor((seconds % 86400) / 3600);
  if (hours) parts.push(`${hours}h`);
  parts.push(`${Math.floor((seconds % 3600) / 60)}m`, `${seconds % 60}s`);
  return parts.join(' ');
}

function running() {
  return !errors.status && data.status?.state === 'running';
}

function updateButtons() {
  const state = !errors.status && data.status?.state;
  document.querySelector('[data-action="start"]').disabled = busy || !['stopped', 'crashed'].includes(state);
  for (const action of ['stop', 'restart']) {
    document.querySelector(`[data-action="${action}"]`).disabled = busy || !running();
  }
  const currentMap = data.status?.map?.toLowerCase();
  for (const el of byId('map-list').querySelectorAll('button')) {
    el.disabled = busy || Boolean(errors.maps) || !running() || el.dataset.name.toLowerCase() === currentMap;
  }
  for (const el of byId('mod-list').querySelectorAll('button')) el.disabled = busy || Boolean(errors.mods);
  const canApply = !busy && !errors.mods && ['running', 'stopped', 'crashed'].includes(state);
  byId('apply-restart').disabled = !canApply;
  byId('workshop-restart').disabled = !canApply;
  text('workshop-restart', running() ? 'Apply & restart' : 'Apply & start');
  byId('workshop-submit').disabled = workshopSubmitting || inflight.has('workshop') || !data.workshop || Boolean(errors.workshop) || data.workshop.state === 'running';
  byId('workshop-url').readOnly = workshopSubmitting || data.workshop?.state === 'running';
  for (const el of document.querySelectorAll('[data-refresh]')) el.disabled = inflight.has(el.dataset.refresh);
}

function renderStatus() {
  const status = errors.status ? null : data.status;
  message('connection', errors.status ? `Status unavailable: ${errors.status} Retrying automatically.` : '');
  const live = status?.query_reachable;
  const starting = status?.state === 'running' && !live && status.uptime_seconds < 12;
  let phase = errors.status ? 'Disconnected' : 'Connecting';
  let tone = errors.status ? 'error' : 'neutral';
  if (status) {
    switch (status.state) {
      case 'running':
        phase = live ? 'Online' : starting ? 'Starting' : 'Query offline';
        tone = live ? 'live' : 'wait';
        break;
      case 'restarting': phase = 'Restarting'; tone = 'wait'; break;
      case 'stopping': phase = 'Stopping'; tone = 'wait'; break;
      case 'stopped': phase = 'Stopped'; break;
      case 'crashed': phase = 'Game exited'; tone = 'error'; break;
    }
  }
  byId('signal').dataset.tone = tone;
  text('signal-text', phase);
  text('server-name', status?.server_name || (starting ? 'Waiting for the game to answer.' : status?.state === 'stopped' ? 'Start the game to open the server.' : status ? 'Game process and live status' : 'Waiting for server status.'));
  text('current-map', status?.map || (starting ? 'Starting game' : errors.status ? 'Status unavailable' : status ? 'No active map' : 'Checking status'));
  text('process', status?.pid ? `PID ${status.pid}` : status ? phase : '\u2014');
  text('players', live ? `${status.players} / ${status.max_players}` : '\u2014');
  text('uptime', status?.pid ? uptime(status.uptime_seconds) : '\u2014');
  text('query', live ? 'Reachable' : status?.state === 'running' ? 'No reply' : '\u2014');
  message('game-error', status?.last_error || '');
  if (view === 'maps') renderMaps();
}

function renderLogs() {
  const error = errors.logs;
  const lines = data.logs?.lines;
  const pre = byId('log-lines');
  const scroll = byId('log-scroll');
  const end = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight <= 16;
  message('log-message', error ? `Console unavailable: ${error}` : !lines ? 'Loading console output\u2026' : lines.length ? '' : 'No output yet. Start the server to see its console.', error ? 'error' : '');
  message('log-count', lines?.length ? `${lines.length} ${lines.length === 1 ? 'line' : 'lines'}` : '');
  pre.hidden = !lines?.length;
  const output = lines?.join('\n') || '';
  if (output !== renderedLogs) {
    renderedLogs = output;
    pre.textContent = output;
    if (end) scroll.scrollTop = scroll.scrollHeight;
  }
}

function ledgerRow(index, name, meta) {
  const row = node('li');
  const identity = node('div', undefined, 'identity');
  identity.append(node('strong', name), node('small', meta));
  const marker = node('span', ledgerIndex(index + 1), 'annotation');
  marker.setAttribute('aria-hidden', 'true');
  row.append(marker, identity);
  return row;
}

function actionButton(label, name) {
  const el = node('button', label);
  el.type = 'button';
  el.dataset.name = name;
  el.setAttribute('aria-label', `${label} ${name}`);
  return el;
}

function renderMaps() {
  const catalog = data.maps?.maps;
  const current = errors.status ? '' : data.status?.map?.toLowerCase();
  const term = byId('map-filter').value.trim().toLowerCase();
  const filtered = catalog?.filter(item => item.name.toLowerCase().includes(term) || item.source.toLowerCase().includes(term));
  const error = errors.maps;
  const detail = error ? `Map catalog unavailable: ${error}` : !catalog ? 'Loading the map catalog\u2026' : !catalog.length ? 'No maps found. Maps appear when the game or an enabled map add-on is installed.' : !filtered.length ? 'No maps match your search.' : '';
  message('maps-message', detail, error ? 'error' : '');
  text('map-count', filtered ? `${filtered.length} of ${catalog.length} maps` : '');
  const key = JSON.stringify([filtered, current]);
  if (key === renderedMaps) return;
  renderedMaps = key;
  const fragment = document.createDocumentFragment();
  for (const [index, item] of (filtered || []).entries()) {
    const live = item.name.toLowerCase() === current;
    const row = ledgerRow(index, item.name, live ? `${item.source} / Current map` : item.source);
    row.classList.toggle('map-active', live);
    const button = actionButton(live ? 'Current map' : 'Change map', item.name);
    row.append(button);
    fragment.append(row);
  }
  replaceRows('map-list', fragment);
}

function renderMods() {
  const mods = data.mods?.mods;
  const error = errors.mods;
  const detail = error ? `Mod inventory unavailable: ${error}` : !mods ? 'Reading installed mods\u2026' : !mods.length ? 'No mods found. Drop VPK add-ons or SMX plugins into the mods volume, then refresh.' : '';
  message('mods-message', detail, error ? 'error' : '');
  byId('apply-mods').hidden = !data.mods?.pending_restart;
  renderWorkshopApply();
  const key = JSON.stringify(mods);
  if (key === renderedMods) return;
  renderedMods = key;
  const fragment = document.createDocumentFragment();
  for (const [index, item] of (mods || []).entries()) {
    const kind = item.kind === 'vpk' ? 'VPK add-on' : 'SourceMod plugin';
    const row = ledgerRow(index, item.name, `${kind} / ${item.enabled ? 'Enabled' : 'Disabled'}`);
    if (item.managed) {
      const button = actionButton(item.enabled ? 'Disable' : 'Enable', item.name);
      button.dataset.kind = item.kind;
      button.dataset.enabled = String(!item.enabled);
      row.append(button);
    } else {
      row.append(node('span', 'Installed only', 'annotation'));
    }
    fragment.append(row);
  }
  replaceRows('mod-list', fragment);
}

function replaceRows(id, fragment) {
  const list = byId(id);
  const focused = list.contains(document.activeElement) && document.activeElement.dataset.name;
  const kind = focused && document.activeElement.dataset.kind;
  list.replaceChildren(fragment);
  if (focused) findButton(list, focused, kind)?.focus();
}

function findButton(list, name, kind) {
  return [...list.querySelectorAll('button')].find(el => el.dataset.name === name && el.dataset.kind === kind);
}

function renderRankings() {
  const result = data.rankings;
  const error = errors.rankings;
  const detail = error ? `Rankings unavailable: ${error}` : !result ? 'Loading rankings\u2026' : !result.players.length ? 'No players ranked yet. Players appear after the stats plugin sends an event.' : '';
  message('rankings-message', detail, error ? 'error' : '');
  message('dropped', result?.dropped_events ? `${number.format(result.dropped_events)} stats ${result.dropped_events === 1 ? 'event' : 'events'} could not be recorded since the dashboard started.` : '');
  byId('rankings-table').hidden = !result?.players.length;
  byId('rankings-hint').hidden = !result?.players.length;
  const key = JSON.stringify(result?.players);
  if (key === renderedRankings) return;
  renderedRankings = key;
  const fragment = document.createDocumentFragment();
  for (const player of result?.players || []) {
    const row = node('tr');
    const rank = node('th', ledgerIndex(player.rank));
    rank.scope = 'row';
    const name = node('td', player.name || 'Unnamed player');
    name.append(node('small', player.steam_id));
    row.append(rank, name);
    for (const field of ['points', 'common_kills', 'special_kills', 'headshots', 'revives', 'campaigns']) {
      row.append(node('td', number.format(player[field])));
    }
    fragment.append(row);
  }
  byId('ranking-rows').replaceChildren(fragment);
}

function renderWorkshopApply() {
  const job = data.workshop;
  byId('apply-workshop').hidden = !data.mods?.pending_restart || job?.state === 'running' || !job?.items.some(item => item.status === 'installed');
}

function renderWorkshop() {
  const job = data.workshop;
  const error = errors.workshop;
  const phases = { running: 'Installing', complete: 'Install complete', partial: 'Install partially complete', failed: 'Install failed' };
  const tone = error || job?.state === 'failed' ? 'error' : ['running', 'partial'].includes(job?.state) ? 'wait' : '';
  let summary = '';
  if (error) summary = `Workshop status unavailable: ${error} Retrying automatically.`;
  else if (!job) summary = 'Checking Workshop status\u2026';
  else if (job.state === 'running' && !job.total) summary = 'Reading the Workshop item or collection\u2026';
  else if (job.state !== 'idle') {
    summary = `${phases[job.state]}.`;
    if (job.total) summary += ` ${job.finished} of ${job.total} items processed.`;
    if (job.error) summary += ` ${job.error}`;
  }
  message('workshop-status', summary, tone);
  renderWorkshopApply();
  const key = JSON.stringify(job);
  if (key === renderedWorkshop) return;
  renderedWorkshop = key;
  const fragment = document.createDocumentFragment();
  const statuses = { installed: ['Installed', 'live'], skipped: ['Skipped', ''], failed: ['Failed', 'error'] };
  for (const [index, item] of (job?.items || []).entries()) {
    const label = `Workshop item ${item.id}`;
    const detail = item.title ? `${label}${item.message ? ` / ${item.message}` : ''}` : (item.message || '');
    const row = ledgerRow(index, item.title || label, detail);
    const [status, stateTone] = statuses[item.status];
    const badge = node('span', status, 'annotation');
    badge.dataset.tone = stateTone;
    row.append(badge);
    fragment.append(row);
  }
  byId('workshop-items').replaceChildren(fragment);
  if (job?.state !== 'running' && job?.items.some(item => item.status === 'installed')) refresh('mods');
}

async function submitWorkshop(event) {
  event.preventDefault();
  if (byId('workshop-submit').disabled) return;
  const input = byId('workshop-url');
  workshopSubmitting = true;
  updateButtons();
  message('workshop-feedback', 'Starting the Workshop install\u2026', 'wait');
  try {
    data.workshop = await api('workshop', { url: input.value.trim() });
    delete errors.workshop;
    input.value = '';
    message('workshop-feedback', '');
    renderWorkshop();
  } catch (error) {
    if (error.status === 409) {
      message('workshop-feedback', 'Another install is in progress. Checking its status.', 'wait');
      await load('workshop');
      message('workshop-feedback', '');
    } else {
      message('workshop-feedback', errorText(error), 'error');
    }
  } finally {
    workshopSubmitting = false;
    updateButtons();
  }
}

const render = { status: renderStatus, logs: renderLogs, maps: renderMaps, mods: renderMods, rankings: renderRankings, workshop: renderWorkshop };

async function perform(endpoint, body, feedback, waiting, success, refreshEndpoints = []) {
  if (busy) return;
  busy = true;
  const focused = document.activeElement;
  const container = focused.closest('.ledger');
  updateButtons();
  message(feedback, waiting, 'wait');
  try {
    await api(endpoint, body);
    message(feedback, success);
    await Promise.all(refreshEndpoints.map(refresh));
  } catch (error) {
    message(feedback, errorText(error), 'error');
    if (endpoint === 'server') await refresh('status');
  } finally {
    busy = false;
    updateButtons();
    if (document.activeElement === document.body && !focused.closest('[hidden]')) {
      if (!focused.disabled && focused.isConnected) focused.focus();
      else if (container) findButton(container, focused.dataset.name, focused.dataset.kind)?.focus();
    }
  }
}

function serverAction(action, scope) {
  const waiting = { start: 'Starting the game\u2026', stop: 'Waiting for the game to quit\u2026', restart: 'Restarting the game\u2026' };
  const success = { start: 'Game process started.', stop: 'Game process stopped.', restart: 'Game process restarted.' };
  const refreshEndpoints = scope === 'workshop' ? ['status', 'mods', 'maps'] : scope === 'mods' ? ['status', 'mods'] : ['status', 'logs'];
  perform('server', { action }, `${scope}-feedback`, waiting[action], success[action], refreshEndpoints);
}

document.addEventListener('click', event => {
  const button = event.target.closest('button');
  if (!button) return;
  const { action, refresh: endpoint, name, kind, enabled } = button.dataset;
  if (endpoint) load(endpoint);
  else if (action) serverAction(action, 'server');
  else if (button.id === 'apply-restart') serverAction('restart', 'mods');
  else if (button.id === 'workshop-restart') serverAction(running() ? 'restart' : 'start', 'workshop');
  else if (kind) perform('mods', { kind, name, enabled: enabled === 'true' }, 'mods-feedback', `Saving ${name}\u2026`, `${name}: change saved.`, ['mods']);
  else if (name) perform('maps', { name }, 'maps-feedback', `Sending changelevel for ${name}\u2026`, `Map change requested: ${name}.`, ['status']);
});
byId('workshop-form').addEventListener('submit', submitWorkshop);
byId('map-filter').addEventListener('input', () => {
  renderMaps();
  updateButtons();
});
window.addEventListener('hashchange', showView);
document.addEventListener('visibilitychange', () => { if (!document.hidden) tick(); });

function tick() {
  if (!workshopSubmitting && (!data.workshop || errors.workshop || data.workshop.state === 'running')) load('workshop');
  if (document.hidden) return;
  load('status');
  if (view === 'server') load('logs');
}

showView();
tick();
setInterval(tick, 2000);
setInterval(() => {
  if (!document.hidden && !busy && ['rankings', 'mods'].includes(view)) load(view);
}, 10000);
