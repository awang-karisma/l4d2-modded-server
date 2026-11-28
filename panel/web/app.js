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
    throw new Error(payload?.error || `HTTP ${response.status}`);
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
  byId('apply-restart').disabled = busy || Boolean(errors.mods) || !['running', 'stopped', 'crashed'].includes(state);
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

const render = { status: renderStatus, logs: renderLogs, maps: renderMaps, mods: renderMods, rankings: renderRankings };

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
  const refreshEndpoints = scope === 'mods' ? ['status', 'mods'] : ['status', 'logs'];
  perform('server', { action }, `${scope}-feedback`, waiting[action], success[action], refreshEndpoints);
}

document.addEventListener('click', event => {
  const button = event.target.closest('button');
  if (!button) return;
  const { action, refresh: endpoint, name, kind, enabled } = button.dataset;
  if (endpoint) load(endpoint);
  else if (action) serverAction(action, 'server');
  else if (button.id === 'apply-restart') serverAction('restart', 'mods');
  else if (kind) perform('mods', { kind, name, enabled: enabled === 'true' }, 'mods-feedback', `Saving ${name}\u2026`, `${name}: change saved.`, ['mods']);
  else if (name) perform('maps', { name }, 'maps-feedback', `Sending changelevel for ${name}\u2026`, `Map change requested: ${name}.`, ['status']);
});
byId('map-filter').addEventListener('input', () => {
  renderMaps();
  updateButtons();
});
window.addEventListener('hashchange', showView);
document.addEventListener('visibilitychange', () => { if (!document.hidden) tick(); });

function tick() {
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
