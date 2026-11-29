'use strict';

const byId = id => document.getElementById(id);
const nav = [...document.querySelectorAll('[data-view]')];
const sections = ['server', 'console', 'commands', 'maps', 'mods', 'rankings', 'config'];
const inflight = new Map();
const data = {};
const errors = {};
const number = new Intl.NumberFormat();
const ledgerIndex = n => String(n).padStart(2, '0');
let view;
let busy = false;
let workshopSubmitting = false;
let workshopSource;
let eventsSource;
const commandHistory = [];
let historyIndex = -1;
let workshopConnection = 'connecting';
let renderedWorkshop;
let knownWorkshopJobs = new Set();
let seenWorkshopInstalls = new Set();
let renderedMaps = '';
const mapGroupOpen = new Map();
const searchedMapGroupOpen = new Map();
let mapSearchTerm = '';
const mapOrder = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
const builtinCampaigns = {
  1: 'Dead Center', 2: 'Dark Carnival', 3: 'Swamp Fever', 4: 'Hard Rain',
  5: 'The Parish', 6: 'The Passing', 7: 'The Sacrifice', 8: 'No Mercy',
  9: 'Crash Course', 10: 'Death Toll', 11: 'Dead Air', 12: 'Blood Harvest',
  13: 'Cold Stream', 14: 'The Last Stand'
};
let renderedMods;
let renderedRankings;
let renderedServerPlayers = '';
let lastStatusFingerprint = null;
let configBusy = false;
let configDraft = null;
let configSaved = {};
let configEdited = new Set();
const configNames = ['hostname', 'sv_region', 'sv_steamgroup', 'sv_steamgroup_exclusive', 'z_difficulty', 'sv_gametypes', 'sv_consistency', 'sv_allow_lobby_connect_only', 'sv_cheats', 'sv_alltalk', 'sv_voiceenable', 'sv_logbans', 'sv_logecho', 'sv_logfile', 'sv_log_onefile'];
let adminsBusy = false;
let adminsEditingSteam2 = null;
let adminsHistoryFilter = '';
const ADMIN_PRESETS = new Set(['99:z', '50:abcdefghijkmn', '20:bcdfgjk']);
const adminLastSeenFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });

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
    signal: AbortSignal.timeout(post ? (endpoint.startsWith('config/') ? 45000 : 19000) : 6000),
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
  setDownloadDetailsOpen(false);
  if (target === view) return;
  view = target;
  for (const id of sections) byId(`view-${id}`).hidden = id !== view;
  for (const link of nav) {
    if (link.dataset.view === view) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  document.title = `${view[0].toUpperCase()}${view.slice(1)} / Field Ledger`;
  if (view === 'server') {
    load('server/stats');
  } else if (view === 'console' || view === 'commands') {
    if (!data.logs) load('logs');
    else renderLogs();
    if (view === 'commands') loadCommands();
  } else if (view === 'config') {
    load('config');
    load('admins');
  } else {
    load(view);
  }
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

function formatEngineMinutes(minutes) {
  const total = Math.max(0, Math.floor(minutes));
  const days = Math.floor(total / 1440);
  const hours = Math.floor((total % 1440) / 60);
  const mins = total % 60;
  const parts = [];
  if (days) parts.push(`${days}d`);
  if (hours || days) parts.push(`${hours}h`);
  parts.push(`${mins}m`);
  return parts.join(' ');
}

function statusFingerprint(status) {
  return JSON.stringify([
    status?.state,
    status?.query_reachable,
    status?.map,
    status?.players,
    status?.humans,
    status?.bots,
    status?.connects,
    status?.map_changes,
  ]);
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
  const queueActive = (data.workshop?.jobs || []).some(job => ['queued', 'running'].includes(job.state));
  byId('apply-restart').disabled = !canApply || queueActive;
  byId('workshop-restart').disabled = !canApply || queueActive;
  text('workshop-restart', running() ? 'Apply & restart' : 'Apply & start');
  byId('workshop-submit').disabled = workshopSubmitting;
  byId('workshop-url').readOnly = workshopSubmitting;
  const configReady = Boolean(data.config) && !errors.config && !configBusy && !inflight.has('config');
  const bridgeReady = configReady && ['ready', 'error'].includes(data.config.bridge);
  byId('config-save').disabled = !configReady || !configEdited.size;
  byId('config-push').disabled = !bridgeReady;
  byId('config-pull').disabled = !bridgeReady;
  byId('config-form').querySelectorAll('input').forEach(input => { input.disabled = !configReady; });
  byId('command-execute').disabled = commandExecuting || !running();
  byId('command-copy').disabled = commandExecuting;
  byId('console-submit').disabled = commandExecuting;
  for (const chip of document.querySelectorAll('.chip')) chip.disabled = commandExecuting;
  const adminsMutating = adminsBusy || inflight.has('admins');
  for (const el of byId('admins-section').querySelectorAll('button[data-admin-action], #admin-submit, #admin-cancel')) {
    el.disabled = adminsMutating || el.dataset.adminUnauthorized === 'true';
  }
  for (const el of document.querySelectorAll('[data-refresh]')) {
    const target = el.dataset.refresh;
    el.disabled = inflight.has(target) || (target === 'config' && configBusy) || (target === 'admins' && adminsBusy);
  }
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
  let playersText = '\u2014';
  if (live) {
    playersText = typeof status.humans === 'number' && typeof status.bots === 'number'
      ? `${status.players} / ${status.max_players} (${status.humans} human, ${status.bots} bot)`
      : `${status.players} / ${status.max_players}`;
  }
  text('players', playersText);
  text('uptime', status?.pid ? uptime(status.uptime_seconds) : '\u2014');
  text('query', live ? 'Reachable' : status?.state === 'running' ? 'No reply' : '\u2014');
  const version = typeof status?.version === 'string' ? status.version.trim() : '';
  byId('version-row').hidden = !version;
  text('server-version', version || '\u2014');

  const hasRconStats = Boolean(status?.stats_available);
  text(
    'engine-telemetry-source',
    hasRconStats ? 'RCON stats' : errors.status ? 'Status unavailable' : !status ? 'Checking\u2026' : status.state === 'running' ? 'Awaiting RCON stats' : phase
  );
  text('stat-fps', hasRconStats && typeof status.fps === 'number' ? `${status.fps.toFixed(2)} fps` : '\u2014');
  text('stat-cpu', hasRconStats && typeof status.cpu_percent === 'number' ? `${status.cpu_percent.toFixed(1)}%` : '\u2014');
  text(
    'stat-net',
    hasRconStats && typeof status.net_in_kbps === 'number' && typeof status.net_out_kbps === 'number'
      ? `${status.net_in_kbps.toFixed(1)} / ${status.net_out_kbps.toFixed(1)} KB/s`
      : '\u2014'
  );
  text('stat-connects', hasRconStats && typeof status.connects === 'number' ? number.format(status.connects) : '\u2014');
  text('stat-map-changes', hasRconStats && typeof status.map_changes === 'number' ? number.format(status.map_changes) : '\u2014');
  text('stat-engine-uptime', hasRconStats && typeof status.engine_uptime_minutes === 'number' ? formatEngineMinutes(status.engine_uptime_minutes) : '\u2014');

  message('game-error', status?.last_error || '');
  renderServerStats();
  if (view === 'maps') renderMaps();
}

function playerTeamLabel(player) {
  if (player.team_name) return player.team_name;
  if (player.team === 2) return 'Survivor';
  if (player.team === 3) return 'Infected';
  if (player.team === 1) return 'Spectator';
  return '\u2014';
}

function renderServerStats() {
  const stats = data['server/stats'];
  const error = errors['server/stats'];
  const status = !errors.status ? (data.status || stats?.status) : stats?.status;
  const totals = stats?.totals;

  if (error && !stats) {
    text('server-totals-source', 'Unavailable');
    for (const id of ['total-tracked-players', 'total-points', 'total-common-kills', 'total-special-kills', 'total-headshots', 'total-revives', 'total-campaigns', 'server-config-mode', 'server-active-mods', 'server-bridge']) {
      text(id, '\u2014');
    }
    message('server-dropped-events', '');
  } else if (!stats) {
    text('server-totals-source', 'Loading\u2026');
    for (const id of ['total-tracked-players', 'total-points', 'total-common-kills', 'total-special-kills', 'total-headshots', 'total-revives', 'total-campaigns', 'server-config-mode', 'server-active-mods', 'server-bridge']) {
      text(id, '\u2014');
    }
    message('server-dropped-events', '');
  } else {
    if (totals?.available) {
      text(
        'server-totals-source',
        typeof totals.active_7d === 'number' ? `rankings.db \u00b7 ${number.format(totals.active_7d)} active 7d` : 'rankings.db'
      );
      text(
        'total-tracked-players',
        `${number.format(totals.tracked_players ?? 0)} \u00b7 ${number.format(totals.active_24h ?? 0)} active 24h`
      );
      text('total-points', number.format(totals.total_points ?? 0));
      text('total-common-kills', number.format(totals.total_common_kills ?? 0));
      text('total-special-kills', number.format(totals.total_special_kills ?? 0));
      text('total-headshots', number.format(totals.total_headshots ?? 0));
      text('total-revives', number.format(totals.total_revives ?? 0));
      text('total-campaigns', number.format(totals.total_campaigns ?? 0));
      message(
        'server-dropped-events',
        totals.dropped_events > 0
          ? `${number.format(totals.dropped_events)} stats ${totals.dropped_events === 1 ? 'event' : 'events'} dropped since dashboard start.`
          : ''
      );
    } else {
      text('server-totals-source', 'Database unavailable');
      for (const id of ['total-tracked-players', 'total-points', 'total-common-kills', 'total-special-kills', 'total-headshots', 'total-revives', 'total-campaigns']) {
        text(id, '\u2014');
      }
      message('server-dropped-events', '');
    }

    const cfg = stats.config;
    const modeParts = [cfg?.difficulty, cfg?.gametypes].filter(Boolean);
    text('server-config-mode', modeParts.length ? modeParts.join(' \u00b7 ') : '\u2014');

    const mods = stats.mods;
    text(
      'server-active-mods',
      mods?.available
        ? `${number.format(mods.enabled_addons ?? 0)}/${number.format(mods.total_addons ?? 0)} add-ons \u00b7 ${number.format(mods.enabled_plugins ?? 0)}/${number.format(mods.total_plugins ?? 0)} plugins`
        : '\u2014'
    );

    const bridgeLabels = { ready: 'Ready', waiting: 'Waiting', offline: 'Offline', unavailable: 'Unavailable', error: 'Error' };
    text('server-bridge', bridgeLabels[cfg?.bridge] || '\u2014');
  }

  const players = Array.isArray(stats?.players) ? stats.players : [];
  const source = stats?.players_source || 'none';
  const available = Boolean(stats?.players_available);
  const isRunning = status?.state === 'running';

  let countText = '\u2014';
  if (!stats && !error) countText = 'Loading';
  else if (stats && !isRunning) countText = 'Offline';
  else if (stats && !available) countText = 'Unavailable';
  else if (stats && players.length === 0) countText = '0 online';
  else if (stats) {
    const botCount = players.filter(p => p.bot).length;
    const humanCount = players.length - botCount;
    countText = `${number.format(players.length)} online \u00b7 ${number.format(humanCount)} human, ${number.format(botCount)} bot`;
  }
  text('online-players-count', countText);
  text(
    'online-players-source',
    isRunning && available ? (source === 'bridge' ? 'SourceMod bridge' : source === 'rcon' ? 'RCON status' : '') : ''
  );

  const detail = error && !stats
    ? `Server stats unavailable: ${error}`
    : !stats
    ? 'Loading player roster\u2026'
    : !isRunning
    ? 'Server is not running. Start the server to inspect connected players.'
    : !available
    ? 'Player list unavailable right now. Waiting for SourceMod bridge or RCON status.'
    : !players.length
    ? 'No players currently connected.'
    : '';
  message('server-players-message', detail, error && !stats ? 'error' : '');

  const showTable = Boolean(stats && isRunning && available && players.length > 0);
  byId('server-players-table-wrap').hidden = !showTable;
  byId('server-players-hint').hidden = !showTable;
  if (!showTable) {
    if (renderedServerPlayers !== '') {
      renderedServerPlayers = '';
      byId('server-player-rows').replaceChildren();
    }
    return;
  }

  const key = JSON.stringify([source, players]);
  if (key === renderedServerPlayers) return;
  renderedServerPlayers = key;

  const fragment = document.createDocumentFragment();
  for (const player of players) {
    const row = node('tr');

    const playerCell = node('td', undefined, 'player-cell');
    const nameRow = node('div', undefined, 'player-name-row');
    nameRow.append(node('strong', player.name || 'Unnamed player'));
    if (player.bot) nameRow.append(node('span', 'Bot', 'player-bot-badge'));
    const identity = player.steam2 || player.steam_id || (player.userid ? `UserID #${player.userid}` : '\u2014');
    playerCell.append(nameRow, node('small', identity));

    const teamLabel = playerTeamLabel(player);
    const teamCell = node('td', teamLabel, 'player-team');
    if (teamLabel !== '\u2014') teamCell.dataset.team = teamLabel.toLowerCase();

    const isSpectator = player.team === 1 || teamLabel.toLowerCase() === 'spectator';
    const statusCell = node('td', undefined, 'player-status');
    if (source === 'bridge' && isSpectator) {
      statusCell.textContent = 'Spectating';
      statusCell.dataset.alive = 'spectator';
    } else if (source === 'bridge' && typeof player.alive === 'boolean') {
      statusCell.textContent = player.alive ? 'Alive' : 'Dead';
      statusCell.dataset.alive = String(player.alive);
    } else {
      statusCell.textContent = player.state || '\u2014';
    }

    const healthCell = node('td', '\u2014', 'player-health');
    if (source === 'bridge' && !isSpectator) {
      if (player.alive === false) {
        healthCell.textContent = '0';
        healthCell.dataset.alive = 'false';
      } else if (player.alive && typeof player.health === 'number') {
        healthCell.textContent = `${number.format(player.health)} HP`;
        healthCell.dataset.alive = 'true';
      }
    }

    const pingText = typeof player.ping === 'number' && player.ping > 0 ? `${number.format(player.ping)} ms` : '\u2014';
    const pingCell = node('td', pingText);
    const connectedCell = node('td', player.connected || '\u2014');

    row.append(playerCell, teamCell, statusCell, healthCell, pingCell, connectedCell);
    fragment.append(row);
  }
  byId('server-player-rows').replaceChildren(fragment);
}

function renderLogs() {
  const error = errors.logs;
  const lines = data.logs?.lines;
  const filter = byId('console-filter').value.trim().toLowerCase();
  text('commands-filter-toggle', filter ? 'Filter active' : 'Filter');
  byId('commands-filter-toggle').dataset.active = String(Boolean(filter));
  const filtered = lines ? (filter ? lines.filter(line => line.toLowerCase().includes(filter)) : lines) : null;
  const consoleOutput = filtered?.join('\n') || '';
  for (const prefix of ['console', 'commands-console']) {
    const consolePre = byId(`${prefix}-lines`);
    const consoleScroll = byId(`${prefix}-scroll`);
    const autoScroll = byId(`${prefix}-autoscroll`).checked || (consoleScroll.scrollHeight - consoleScroll.scrollTop - consoleScroll.clientHeight <= 16);
    message(
      `${prefix}-message`,
      error ? `Console unavailable: ${error}`
        : !filtered ? 'Loading console output\u2026'
        : filtered.length ? ''
        : filter ? 'No matching console lines.'
        : 'No output yet. Start the server to see its console.',
      error ? 'error' : '',
    );
    consolePre.hidden = !filtered?.length;
    if (consolePre.textContent !== consoleOutput) {
      consolePre.textContent = consoleOutput;
      if (autoScroll) consoleScroll.scrollTop = consoleScroll.scrollHeight;
    }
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

function mapGroup(item) {
  if (item.category === 'builtin') {
    const campaign = /^c(\d+)m\d+_/i.exec(item.name);
    const title = campaign && builtinCampaigns[Number(campaign[1])];
    return title ? { key: `campaign:${campaign[1]}`, title, description: 'Built-in campaign' }
      : { key: 'builtin:other', title: 'Other built-in maps', description: 'Built-in' };
  }
  if (item.category === 'downloaded' && item.source) {
    return { key: `vpk:${item.source}`, title: item.source, description: 'Downloaded VPK source' };
  }
  return item.category === 'downloaded'
    ? { key: 'downloaded:unknown', title: 'Unknown source', description: 'Downloaded maps' }
    : { key: 'loose:other', title: 'Other loose maps', description: 'Unrecognized or manually installed maps' };
}

function mapGroupTitle(group) {
  if (!group.key.startsWith('vpk:')) return group.title;
  const supplied = group.maps.find(item => typeof item.workshop_title === 'string' && item.workshop_title.trim());
  if (supplied) return supplied.workshop_title.trim();
  if (group.maps.length < 2) return group.title;
  const chapters = group.maps.map(item => /^(.+)_([0-9]+)$/.exec(item.name));
  if (chapters.some(chapter => !chapter)) return group.title;
  const base = chapters[0][1];
  const numbers = new Set(chapters.map(chapter => Number(chapter[2])));
  return chapters.every(chapter => chapter[1].toLowerCase() === base.toLowerCase()) && numbers.size === chapters.length
    ? base : group.title;
}

function renderMaps() {
  const catalog = data.maps?.maps;
  const current = errors.status ? '' : data.status?.map?.toLowerCase();
  const term = byId('map-filter').value.trim().toLowerCase();
  if (term !== mapSearchTerm) {
    searchedMapGroupOpen.clear();
    mapSearchTerm = term;
  }
  const category = byId('map-category').value;
  const groups = new Map();
  for (const item of catalog || []) {
    const group = mapGroup(item);
    if (!groups.has(group.key)) groups.set(group.key, { ...group, maps: [] });
    groups.get(group.key).maps.push(item);
  }
  for (const group of groups.values()) group.title = mapGroupTitle(group);
  const filteredGroups = [...groups.values()].map(group => ({
    ...group,
    maps: group.maps.filter(item => (category === 'all' || item.category === category) &&
      [item.name, item.source, group.title].some(value => (value || '').toLowerCase().includes(term)))
  })).filter(group => group.maps.length);
  const filteredCount = filteredGroups.reduce((count, group) => count + group.maps.length, 0);
  const error = errors.maps;
  const detail = error ? `Map catalog unavailable: ${error}` : !catalog ? 'Loading the map catalog\u2026' : !catalog.length ? 'No maps found. Maps appear when the game or an enabled map add-on is installed.' : !filteredCount ? 'No maps match your search and map type.' : '';
  message('maps-message', detail, error ? 'error' : '');
  text('map-count', catalog ? `${filteredCount} of ${catalog.length} maps` : '');
  const key = JSON.stringify([filteredGroups, current, term]);
  if (key === renderedMaps) return;
  renderedMaps = key;
  const fragment = document.createDocumentFragment();
  for (const group of filteredGroups.sort((a, b) => mapOrder.compare(a.title, b.title) || mapOrder.compare(a.key, b.key))) {
    group.maps.sort((a, b) => mapOrder.compare(a.name, b.name));
    const entry = node('li', undefined, 'map-group');
    const details = node('details');
    details.open = term ? (searchedMapGroupOpen.get(group.key) ?? true) : (mapGroupOpen.get(group.key) ?? false);
    const summary = node('summary');
    const identity = node('span', undefined, 'map-group-identity');
    identity.append(node('strong', group.title), node('small', group.description));
    const live = group.maps.some(item => item.name.toLowerCase() === current);
    summary.append(identity, node('span', `${group.maps.length} ${group.maps.length === 1 ? 'map' : 'maps'}${live ? ' / Current map' : ''}`, 'annotation'));
    summary.addEventListener('click', () => (term ? searchedMapGroupOpen : mapGroupOpen).set(group.key, !details.open));
    const list = node('ul', undefined, 'ledger map-group-list');
    for (const [index, item] of group.maps.entries()) {
      const live = item.name.toLowerCase() === current;
      const type = { builtin: 'Built-in', downloaded: 'Downloaded', other: 'Other loose map' }[item.category] || 'Other loose map';
      const meta = `${type} / ${item.source}`;
      const row = ledgerRow(index, item.name, live ? `${meta} / Current map` : meta);
      row.classList.toggle('map-active', live);
      row.append(actionButton(live ? 'Current map' : 'Change map', item.name));
      list.append(row);
    }
    details.append(summary, list);
    entry.append(details);
    fragment.append(entry);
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
  const jobs = data.workshop?.jobs || [];
  byId('apply-workshop').hidden = !data.mods?.pending_restart || !jobs.some(job => job.items.some(item => item.status === 'installed'));
}

function formatBytes(bytes) {
  if (bytes < 1024) return `${number.format(bytes)} B`;
  const units = ['KiB', 'MiB', 'GiB', 'TiB'];
  let value = bytes / 1024;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit++; }
  return `${number.format(Math.round(value * 10) / 10)} ${units[unit]}`;
}

const workshopJobKey = job => JSON.stringify([job.id, job.workshop_id]);

function updateWorkshopProgress(container, current) {
  const label = container.matches('.workshop-progress-label') ? container : container.querySelector('.workshop-progress-label');
  const progress = label.querySelector('progress');
  progress.max = current.total_bytes > 0 ? current.total_bytes : 1;
  if (current.total_bytes > 0) progress.value = Math.min(current.downloaded_bytes, current.total_bytes);
  else progress.removeAttribute('value');
  const amount = current.total_bytes > 0 ? `${formatBytes(current.downloaded_bytes)} / ${formatBytes(current.total_bytes)} (${Math.min(100, Math.floor(current.downloaded_bytes / current.total_bytes * 100))}%)` : `${formatBytes(current.downloaded_bytes)} downloaded`;
  label.querySelector('.annotation').textContent = amount;
}

function connectWorkshop() {
  if (workshopSource) return;
  workshopConnection = 'connecting';
  renderWorkshop();
  const source = new EventSource('/api/workshop/events');
  workshopSource = source;
  source.addEventListener('open', () => {
    workshopConnection = 'connected';
    knownWorkshopJobs.clear();
    seenWorkshopInstalls.clear();
    renderWorkshop();
  });
  source.addEventListener('error', () => { workshopConnection = 'reconnecting'; renderWorkshop(); });
  source.addEventListener('snapshot', event => {
    try {
      data.workshop = JSON.parse(event.data);
      let installed = false;
      const currentJobs = new Set(data.workshop.jobs.map(workshopJobKey));
      knownWorkshopJobs = new Set([...knownWorkshopJobs].filter(key => currentJobs.has(key)));
      const currentInstalls = new Set();
      for (const job of data.workshop.jobs) {
        for (const item of job.items) {
          if (item.status !== 'installed') continue;
          const key = JSON.stringify([job.id, job.workshop_id, item.id]);
          currentInstalls.add(key);
          if (!seenWorkshopInstalls.has(key)) installed = true;
        }
      }
      seenWorkshopInstalls = currentInstalls;
      if (installed) refresh('mods');
      renderWorkshop();
      knownWorkshopJobs = currentJobs;
      updateButtons();
    } catch (error) {
      message('workshop-feedback', 'Could not read a Workshop queue update.', 'error');
    }
  });
}

function workshopJobTitle(job) {
  const fallback = `Workshop ${job.workshop_id}`;
  const candidates = [
    job.title,
    job.current?.id === job.workshop_id ? job.current.title : '',
    job.items?.length === 1 && job.items[0]?.id === job.workshop_id ? job.items[0].title : '',
  ];
  for (const candidate of candidates) {
    const title = typeof candidate === 'string' ? candidate.trim() : '';
    if (title && title !== fallback) return title;
  }
  return '';
}

function workshopJobLabel(job) {
  return workshopJobTitle(job) || `Workshop ${job.workshop_id}`;
}

function setDownloadDetailsOpen(open, { restoreFocus = false } = {}) {
  const popover = byId('download-details');
  const toggle = byId('download-details-toggle');
  if (!popover || !toggle) return;
  popover.hidden = !open;
  toggle.setAttribute('aria-expanded', String(open));
  if (!open && restoreFocus) toggle.focus();
}

function formatInlineProgress(current) {
  if (current.total_bytes <= 0) return formatBytes(current.downloaded_bytes);
  const pct = Math.min(100, Math.floor(current.downloaded_bytes / current.total_bytes * 100));
  const down = formatBytes(current.downloaded_bytes);
  const total = formatBytes(current.total_bytes);
  const downParts = down.split(' ');
  const totalParts = total.split(' ');
  const compact = downParts.length === 2 && totalParts.length === 2 && downParts[1] === totalParts[1]
    ? `${downParts[0]} / ${total}`
    : `${down} / ${total}`;
  return `${pct}% \u00b7 ${compact}`;
}

function renderDownloadStatus() {
  const jobs = data.workshop?.jobs || [];
  const runningJob = jobs.find(job => job.state === 'running');
  const queuedJobs = jobs.filter(job => job.state === 'queued');
  const queued = queuedJobs.length;
  const latest = jobs[0];
  let status = 'No downloads queued.';
  let detailStatus = 'No downloads queued.';
  let tone = '';
  if (workshopConnection === 'connecting') {
    status = 'Connecting to Workshop\u2026';
    detailStatus = 'Connecting to Workshop queue\u2026';
  } else if (workshopConnection === 'reconnecting') {
    status = 'Disconnected; reconnecting\u2026';
    detailStatus = 'Disconnected from Workshop queue; reconnecting automatically.';
    tone = 'error';
  } else if (runningJob) {
    const label = workshopJobLabel(runningJob);
    status = `Downloading ${label}${queued ? ` (+${queued} queued)` : ''}`;
    detailStatus = `Downloading ${label}${queued ? ` \u00b7 ${queued} queued` : ''}`;
    tone = 'wait';
  } else if (queued === 1) {
    status = `Queued ${workshopJobLabel(queuedJobs[0])}`;
    detailStatus = status;
    tone = 'wait';
  } else if (queued > 1) {
    const nextLabel = workshopJobLabel(queuedJobs[queuedJobs.length - 1]);
    status = `${queued} queued \u00b7 next: ${nextLabel}`;
    detailStatus = `${queued} downloads queued (next: ${nextLabel})`;
    tone = 'wait';
  } else if (latest?.state === 'failed' || latest?.state === 'partial') {
    const label = workshopJobLabel(latest);
    status = latest.state === 'failed' ? `Failed: ${label}` : `Finished with errors: ${label}`;
    detailStatus = latest.state === 'failed'
      ? `Latest download failed: ${label}.`
      : `Latest download finished with errors: ${label}.`;
    tone = 'error';
  } else if (latest?.state === 'complete') {
    const label = workshopJobLabel(latest);
    status = `Complete: ${label}`;
    detailStatus = `Latest download complete: ${label}.`;
    tone = 'live';
  }
  const panel = document.querySelector('.download-status');
  const current = workshopConnection === 'connected' && runningJob?.current;
  panel.dataset.tone = tone;
  panel.dataset.downloading = current ? 'true' : 'false';
  text('download-status-text', status);
  byId('download-status-text').title = detailStatus;
  text('download-details-status', detailStatus);

  byId('download-inline-amount').hidden = !current;
  byId('download-inline-progress').hidden = !current;
  byId('download-progress').hidden = !current;
  if (!current) return;

  text('download-inline-amount', formatInlineProgress(current));
  const inlineProgress = byId('download-inline-progress-bar');
  inlineProgress.max = current.total_bytes > 0 ? current.total_bytes : 1;
  if (current.total_bytes > 0) inlineProgress.value = Math.min(current.downloaded_bytes, current.total_bytes);
  else inlineProgress.removeAttribute('value');

  text('download-progress-label', `Downloading ${current.title || `Workshop item ${current.id}`}`);
  const progress = byId('download-progress-bar');
  progress.max = current.total_bytes > 0 ? current.total_bytes : 1;
  if (current.total_bytes > 0) progress.value = Math.min(current.downloaded_bytes, current.total_bytes);
  else progress.removeAttribute('value');
  text('download-progress-amount', current.total_bytes > 0
    ? `${formatBytes(current.downloaded_bytes)} / ${formatBytes(current.total_bytes)} (${Math.min(100, Math.floor(current.downloaded_bytes / current.total_bytes * 100))}%)`
    : `${formatBytes(current.downloaded_bytes)} downloaded`);
}
function renderWorkshop() {
  renderDownloadStatus();
  const jobs = data.workshop?.jobs || [];
  const active = jobs.filter(job => job.state === 'running').length;
  const queued = jobs.filter(job => job.state === 'queued').length;
  const connection = workshopConnection === 'connected' ? '' : workshopConnection === 'reconnecting' ? 'Disconnected; reconnecting automatically. ' : 'Connecting to Workshop queue. ';
  message('workshop-status', `${connection}${active} running / ${queued} queued / ${jobs.length - active - queued} recent`, workshopConnection === 'connected' ? '' : 'wait');
  renderWorkshopApply();
  const list = byId('workshop-items');
  const open = new Set([...list.querySelectorAll('details[open]')].map(el => el.dataset.job));
  const focused = document.activeElement?.closest('summary')?.parentElement?.dataset.job;
  const key = JSON.stringify(jobs.map(job => ({ ...job, current: job.current && { id: job.current.id, title: job.current.title } })));
  if (key === renderedWorkshop) {
    const details = new Map([...list.querySelectorAll('details[data-job]')].map(el => [el.dataset.job, el]));
    for (const job of jobs) {
      if (job.current) updateWorkshopProgress(details.get(workshopJobKey(job)), job.current);
    }
    return;
  }
  renderedWorkshop = key;
  const fragment = document.createDocumentFragment();
  const states = { queued: 'Queued', running: 'Running', complete: 'Complete', partial: 'Partial', failed: 'Failed' };
  const statuses = { installed: ['Installed', 'live'], skipped: ['Skipped', ''], failed: ['Failed', 'error'] };
  for (const [index, job] of jobs.entries()) {
    const row = node('li', undefined, 'workshop-job');
    row.append(node('span', ledgerIndex(index + 1), 'annotation'));
    const details = node('details');
    const jobKey = workshopJobKey(job);
    details.dataset.job = jobKey;
    details.open = open.has(jobKey) || !knownWorkshopJobs.has(jobKey);
    knownWorkshopJobs.add(jobKey);
    const summary = node('summary');
    const title = workshopJobTitle(job);
    const meta = `${states[job.state] || job.state}${job.total ? ` / ${job.finished} of ${job.total} items processed` : ''}`;
    summary.append(node('strong', title || `Workshop ${job.workshop_id}`));
    summary.append(node('span', title ? `Workshop ${job.workshop_id} / ${meta}` : meta, 'annotation'));
    details.append(summary);
    if (job.error) details.append(node('p', job.error, 'workshop-error'));
    if (job.current) {
      const current = job.current;
      const label = node('label', `Downloading ${current.title || `Workshop item ${current.id}`}`, 'workshop-progress-label');
      label.append(node('progress'), node('span', '', 'annotation'));
      updateWorkshopProgress(label, current);
      details.append(label);
    } else if (job.state === 'running') details.append(node('p', 'Reading Workshop item or collection…', 'annotation'));
    const results = node('ul', undefined, 'ledger workshop-results');
    for (const [itemIndex, item] of job.items.entries()) {
      const label = `Workshop item ${item.id}`;
      const detail = item.title ? `${label}${item.message ? ` / ${item.message}` : ''}` : (item.message || '');
      const result = ledgerRow(itemIndex, item.title || label, detail);
      const [status, tone] = statuses[item.status] || [item.status, ''];
      const badge = node('span', status, 'annotation');
      badge.dataset.tone = tone;
      result.append(badge);
      results.append(result);
    }
    details.append(results);
    row.append(details);
    fragment.append(row);
  }
  list.replaceChildren(fragment);
  if (focused) [...list.querySelectorAll('details')].find(el => el.dataset.job === focused)?.querySelector('summary')?.focus();
}

async function submitWorkshop(event) {
  event.preventDefault();
  if (workshopSubmitting) return;
  const input = byId('workshop-url');
  workshopSubmitting = true;
  updateButtons();
  message('workshop-feedback', 'Adding to the Workshop queue…', 'wait');
  try {
    await api('workshop', { url: input.value.trim() });
    input.value = '';
    message('workshop-feedback', 'Added to the Workshop queue.');
  } catch (error) {
    message('workshop-feedback', errorText(error), 'error');
  } finally {
    workshopSubmitting = false;
    updateButtons();
  }
}

function renderConfig() {
  const result = data.config;
  if (errors.config) {
    message('config-message', `Configuration unavailable: ${errors.config} Refresh to retry.`, 'error');
    text('config-bridge', 'Bridge status unavailable');
    byId('config-bridge').dataset.tone = 'error';
    return;
  }
  if (!result) return;
  const saved = result.values || {};
  if (!configDraft) configDraft = Object.fromEntries(configNames.map(name => [name, saved[name] ?? '']));
  else {
    for (const name of Object.keys(configDraft)) {
      if (!configEdited.has(name) && !(name in saved)) configDraft[name] = '';
    }
    for (const [name, value] of Object.entries(saved)) {
      if (!configEdited.has(name)) configDraft[name] = value;
    }
  }
  configSaved = { ...saved };
  const bridgeLabels = { ready: 'Bridge ready', waiting: 'Bridge waiting for server', offline: 'Bridge offline', unavailable: 'Bridge unavailable', error: 'Bridge error' };
  text('config-bridge', bridgeLabels[result.bridge] || 'Bridge unavailable');
  byId('config-bridge').dataset.tone = result.bridge === 'ready' ? 'live' : result.bridge === 'error' ? 'error' : 'wait';
  message('config-message', result.error || '', result.error ? 'error' : '');
  const fields = byId('config-fields');
  const fragment = document.createDocumentFragment();
  for (const name of Object.keys(configDraft).sort()) {
    const row = node('div', undefined, 'config-row');
    const label = node('label', name);
    const input = node('input');
    input.type = 'text';
    input.name = name;
    input.value = configDraft[name];
    input.autocomplete = 'off';
    input.id = `config-field-${name}`;
    label.htmlFor = input.id;
    const live = node('span', Object.hasOwn(result.live || {}, name) ? result.live[name] : 'Not reported', 'config-live');
    live.setAttribute('aria-label', `Live value for ${name}: ${live.textContent}`);
    row.append(label, input, live);
    fragment.append(row);
  }
  fields.replaceChildren(fragment);
  byId('config-form').hidden = false;
  updateConfigDirty();
}

function updateConfigDirty() {
  text('config-dirty', configEdited.size ? `${configEdited.size} unsaved ${configEdited.size === 1 ? 'change' : 'changes'}` : 'Saved values');
  updateButtons();
}

async function configAction(action) {
  if (configBusy || errors.config || inflight.has('config')) return;
  if (action === 'pull' && configEdited.size && !confirm('Pulling live values will discard your unsaved edits. Continue?')) return;
  configBusy = true;
  updateButtons();
  const waiting = { save: 'Saving desired values…', push: 'Pushing saved values…', pull: 'Pulling live values…' };
  const success = { save: 'Desired values saved. Push saved to send them to the server.', push: 'Saved values sent to the bridge.', pull: 'Live values pulled.' };
  message('config-feedback', waiting[action], 'wait');
  try {
    const values = { ...configSaved };
    for (const name of configEdited) values[name] = configDraft[name];
    await api(action === 'save' ? 'config' : `config/${action}`, action === 'save' ? { values } : {});
    if (action !== 'push') { configEdited.clear(); configDraft = null; }
    message('config-feedback', success[action]);
    await refresh('config');
  } catch (error) {
    message('config-feedback', errorText(error), 'error');
    if (action !== 'save') await refresh('config');
  } finally {
    configBusy = false;
    updateButtons();
  }
}

function adminSourceInfo(source) {
  const key = String(source || '').toLowerCase();
  if (key === 'panel') return { label: 'Panel', tone: 'panel' };
  if (key === 'env' || key === 'sm_admins') return { label: 'SM_ADMINS', tone: 'env' };
  if (key === 'file' || key === 'admins_simple.ini') return { label: 'admins_simple.ini', tone: 'file' };
  return { label: source || 'External', tone: 'env' };
}

function adminLookupMap(admins) {
  const map = new Map();
  for (const admin of admins) {
    for (const raw of [admin.steam2, admin.steam_id]) {
      const key = String(raw || '').trim().toUpperCase();
      if (!key) continue;
      const prev = map.get(key);
      if (!prev || (prev.editable && !admin.editable)) map.set(key, admin);
    }
  }
  return map;
}

function findMatchingAdmin(lookup, player) {
  for (const raw of [player.steam2, player.steam_id]) {
    const key = String(raw || '').trim().toUpperCase();
    if (key && lookup.has(key)) return lookup.get(key);
  }
  return null;
}

function formatAdminLastSeen(ts) {
  if (!ts || ts <= 0) return '';
  const ms = ts > 1e12 ? ts : ts * 1000;
  const date = new Date(ms);
  return Number.isNaN(date.getTime()) ? '' : adminLastSeenFormat.format(date);
}

function syncAdminPresetFromFlags() {
  const flags = byId('admin-flags').value.trim();
  byId('admin-role-preset').value = ADMIN_PRESETS.has(flags) ? flags : 'custom';
}

function resetAdminForm(resetFlags = false) {
  adminsEditingSteam2 = null;
  byId('admin-identity').value = '';
  byId('admin-name').value = '';
  if (resetFlags) {
    byId('admin-flags').value = '99:z';
    syncAdminPresetFromFlags();
  }
  byId('admin-cancel').hidden = true;
  text('admin-submit', 'Save admin');
  text('admins-form-mode', '');
}

function startAdminEdit(admin) {
  const identity = admin.steam2 || admin.steam_id || '';
  adminsEditingSteam2 = identity;
  byId('admin-identity').value = identity;
  byId('admin-name').value = admin.name || '';
  byId('admin-flags').value = admin.flags || '99:z';
  syncAdminPresetFromFlags();
  byId('admin-cancel').hidden = false;
  text('admin-submit', 'Update admin');
  text('admins-form-mode', `Editing ${admin.name || identity}`);
  byId('admin-flags').focus();
}

function renderAdminPickerAction(identity, label, matched) {
  const wrap = node('div', undefined, 'admins-picker-action');
  if (!identity) {
    const btn = node('button', 'Authorizing SteamID\u2026');
    btn.type = 'button';
    btn.disabled = true;
    btn.dataset.adminUnauthorized = 'true';
    wrap.append(btn);
    return wrap;
  }
  if (matched && !matched.editable) {
    const badge = node('span', `Set via ${adminSourceInfo(matched.source).label}`, 'admins-badge admins-badge-source');
    badge.dataset.source = adminSourceInfo(matched.source).tone;
    wrap.append(badge);
    return wrap;
  }
  const btn = node('button', matched ? 'Update' : 'Assign');
  btn.type = 'button';
  btn.dataset.adminAction = 'assign';
  btn.dataset.steam2 = identity;
  if (label) btn.dataset.adminLabel = label;
  wrap.append(btn);
  return wrap;
}

function renderAdmins() {
  const list = byId('admins-list');
  const onlineList = byId('admins-online-list');
  const historyList = byId('admins-history-list');
  if (errors.admins && !data.admins) {
    message('admins-message', `SourceMod admins unavailable: ${errors.admins} Refresh to retry.`, 'error');
    list.hidden = true;
    list.replaceChildren();
    byId('admins-override').hidden = true;
    text('admins-count', '');
    text('admins-online-count', '');
    text('admins-history-count', '');
    message('admins-online-empty', 'Online players unavailable until admin data loads.');
    onlineList.hidden = true;
    onlineList.replaceChildren();
    message('admins-history-empty', 'Connected user history unavailable until admin data loads.');
    historyList.hidden = true;
    historyList.replaceChildren();
    return;
  }
  const result = data.admins;
  if (!result) return;

  byId('admins-override').hidden = !result.has_template_override;
  const admins = result.admins || [];
  const lookup = adminLookupMap(admins);
  text('admins-count', `${admins.length} ${admins.length === 1 ? 'entry' : 'entries'}`);

  if (!admins.length) {
    message('admins-message', 'No SourceMod admins configured yet.');
    list.hidden = true;
    list.replaceChildren();
  } else {
    message('admins-message', '');
    list.hidden = false;
    const fragment = document.createDocumentFragment();
    for (const admin of admins) {
      const li = node('li', undefined, 'admins-row');
      const main = node('div', undefined, 'admins-row-main');
      const primary = admin.name || admin.steam2 || admin.steam_id || 'Unknown';
      main.append(node('strong', primary));
      if (admin.name && (admin.steam2 || admin.steam_id)) {
        main.append(node('small', admin.steam2 || admin.steam_id, 'admins-steam'));
      } else if (!admin.name && admin.steam_id && admin.steam2) {
        main.append(node('small', admin.steam_id, 'admins-steam'));
      }

      const badges = node('div', undefined, 'admins-row-badges');
      badges.append(node('span', admin.flags || '\u2014', 'admins-badge admins-badge-flags'));
      const src = adminSourceInfo(admin.source);
      const srcBadge = node('span', src.label, 'admins-badge admins-badge-source');
      srcBadge.dataset.source = src.tone;
      badges.append(srcBadge);

      const actions = node('div', undefined, 'admins-row-actions');
      const identity = admin.steam2 || admin.steam_id || '';
      if (admin.editable && identity) {
        const editBtn = node('button', 'Edit');
        editBtn.type = 'button';
        editBtn.dataset.adminAction = 'edit';
        editBtn.dataset.steam2 = identity;
        const removeBtn = node('button', 'Remove', 'admins-remove');
        removeBtn.type = 'button';
        removeBtn.dataset.adminAction = 'remove';
        removeBtn.dataset.steam2 = identity;
        if (admin.name) removeBtn.dataset.adminLabel = admin.name;
        actions.append(editBtn, removeBtn);
      } else {
        actions.append(node('span', 'Read-only', 'annotation'));
      }

      li.append(main, badges, actions);
      fragment.append(li);
    }
    list.replaceChildren(fragment);
  }

  const online = result.online || [];
  text('admins-online-count', result.server_running && result.players_available ? `${online.length} online` : '');
  if (!result.server_running) {
    message('admins-online-empty', 'Start the server to pick from online players.');
    onlineList.hidden = true;
    onlineList.replaceChildren();
  } else if (!result.players_available) {
    message('admins-online-empty', 'Player list unavailable until SourceMod bridge is ready.');
    onlineList.hidden = true;
    onlineList.replaceChildren();
  } else if (!online.length) {
    message('admins-online-empty', 'No human players currently online.');
    onlineList.hidden = true;
    onlineList.replaceChildren();
  } else {
    message('admins-online-empty', '');
    onlineList.hidden = false;
    const fragment = document.createDocumentFragment();
    for (const player of online) {
      const li = node('li', undefined, 'admins-picker-item');
      const info = node('div', undefined, 'admins-picker-info');
      info.append(node('strong', player.name || player.steam2 || 'Unknown player'));
      const matched = findMatchingAdmin(lookup, player);
      const metaParts = [];
      if (player.team_name) metaParts.push(player.team_name);
      metaParts.push(player.steam2 || 'Authorizing SteamID\u2026');
      if (matched && matched.editable) metaParts.push(`Panel (${matched.flags})`);
      info.append(node('span', metaParts.join(' \u00b7 '), 'admins-picker-meta'));
      li.append(info, renderAdminPickerAction(player.steam2 || '', player.name || '', matched));
      fragment.append(li);
    }
    onlineList.replaceChildren(fragment);
  }

  const history = result.history || [];
  const query = adminsHistoryFilter.trim().toLowerCase();
  const filtered = query
    ? history.filter(entry => `${entry.name || ''} ${entry.steam2 || ''} ${entry.steam_id || ''}`.toLowerCase().includes(query))
    : history;
  text('admins-history-count', query ? `${filtered.length} of ${history.length}` : `${history.length} ${history.length === 1 ? 'player' : 'players'}`);
  if (!history.length) {
    message('admins-history-empty', 'No connected player history recorded yet.');
    historyList.hidden = true;
    historyList.replaceChildren();
  } else if (!filtered.length) {
    message('admins-history-empty', 'No players match your filter.');
    historyList.hidden = true;
    historyList.replaceChildren();
  } else {
    message('admins-history-empty', '');
    historyList.hidden = false;
    const fragment = document.createDocumentFragment();
    for (const entry of filtered) {
      const li = node('li', undefined, 'admins-picker-item');
      const info = node('div', undefined, 'admins-picker-info');
      const identity = entry.steam2 || entry.steam_id || '';
      info.append(node('strong', entry.name || identity || 'Unknown player'));
      const matched = findMatchingAdmin(lookup, entry);
      const metaParts = [];
      if (identity) metaParts.push(identity);
      metaParts.push(`${number.format(entry.points || 0)} pts`);
      const seen = formatAdminLastSeen(entry.last_seen);
      if (seen) metaParts.push(seen);
      if (matched && matched.editable) metaParts.push(`Panel (${matched.flags})`);
      info.append(node('span', metaParts.join(' \u00b7 '), 'admins-picker-meta'));
      li.append(info, renderAdminPickerAction(identity, entry.name || '', matched));
      fragment.append(li);
    }
    historyList.replaceChildren(fragment);
  }
}

async function mutateAdmin(payload, waitingText, fallbackSuccessText, { clearManual = false } = {}) {
  if (adminsBusy) return;
  adminsBusy = true;
  updateButtons();
  message('admins-feedback', waitingText, 'wait');
  try {
    const result = await api('admins', payload);
    if (result && Array.isArray(result.admins)) {
      data.admins = result;
      delete errors.admins;
    } else {
      await refresh('admins');
    }
    if (clearManual || (adminsEditingSteam2 && adminsEditingSteam2.toUpperCase() === String(payload.identity || '').trim().toUpperCase())) {
      resetAdminForm(false);
    }
    renderAdmins();
    message('admins-feedback', result?.message || fallbackSuccessText);
  } catch (error) {
    message('admins-feedback', errorText(error), 'error');
  } finally {
    adminsBusy = false;
    updateButtons();
  }
}

const render = { status: renderStatus, 'server/stats': renderServerStats, logs: renderLogs, commands: renderCommands, maps: renderMaps, mods: renderMods, rankings: renderRankings, workshop: renderWorkshop, config: renderConfig, admins: renderAdmins };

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
  const refreshEndpoints = scope === 'workshop' ? ['status', 'mods', 'maps'] : scope === 'mods' ? ['status', 'mods'] : ['status', 'server/stats'];
  perform('server', { action }, `${scope}-feedback`, waiting[action], success[action], refreshEndpoints);
}

document.addEventListener('click', event => {
  const button = event.target.closest('button');
  if (!button) return;
  const { action, refresh: endpoint, name, kind, enabled } = button.dataset;
  if (endpoint === 'commands') refreshCommands();
  else if (endpoint === 'config') { load('config'); load('admins'); }
  else if (endpoint) load(endpoint);
  else if (action) serverAction(action, 'server');
  else if (button.id === 'apply-restart') serverAction('restart', 'mods');
  else if (button.id === 'workshop-restart') serverAction(running() ? 'restart' : 'start', 'workshop');
  else if (kind) perform('mods', { kind, name, enabled: enabled === 'true' }, 'mods-feedback', `Saving ${name}\u2026`, `${name}: change saved.`, ['mods']);
  else if (name) perform('maps', { name }, 'maps-feedback', `Sending changelevel for ${name}\u2026`, `Map change requested: ${name}.`, ['status']);
});
byId('config-form').addEventListener('submit', event => { event.preventDefault(); configAction('save'); });
byId('config-form').addEventListener('input', event => {
  const input = event.target;
  if (input.tagName !== 'INPUT') return;
  configDraft[input.name] = input.value;
  if (input.value === (configSaved[input.name] ?? '')) configEdited.delete(input.name);
  else configEdited.add(input.name);
  updateConfigDirty();
});
byId('config-push').addEventListener('click', () => configAction('push'));
byId('config-pull').addEventListener('click', () => configAction('pull'));
byId('admins-section').addEventListener('click', event => {
  const button = event.target.closest('button[data-admin-action]');
  if (!button || button.disabled) return;
  const { adminAction, steam2, adminLabel } = button.dataset;
  if (adminAction === 'edit') {
    const admin = (data.admins?.admins || []).find(entry => (entry.steam2 || entry.steam_id || '') === steam2);
    if (admin) startAdminEdit(admin);
  } else if (adminAction === 'remove') {
    mutateAdmin({ action: 'remove', identity: steam2 }, `Removing ${adminLabel || steam2}\u2026`, 'Admin removed.');
  } else if (adminAction === 'assign') {
    const flags = byId('admin-flags').value.trim();
    if (!flags) {
      message('admins-feedback', 'Enter SourceMod flags (for example 99:z).', 'error');
      byId('admin-flags').focus();
      return;
    }
    mutateAdmin(
      { action: 'upsert', identity: steam2, name: adminLabel || '', flags },
      `Saving ${adminLabel || steam2}\u2026`,
      'Admin saved.'
    );
  }
});
byId('admin-role-preset').addEventListener('change', event => {
  const value = event.target.value;
  if (value !== 'custom') byId('admin-flags').value = value;
  else byId('admin-flags').focus();
});
byId('admin-flags').addEventListener('input', syncAdminPresetFromFlags);
byId('admins-history-filter').addEventListener('input', event => {
  adminsHistoryFilter = event.target.value;
  renderAdmins();
  updateButtons();
});
byId('admin-cancel').addEventListener('click', () => {
  resetAdminForm(true);
  message('admins-feedback', '');
});
byId('admins-form').addEventListener('submit', event => {
  event.preventDefault();
  const identity = byId('admin-identity').value.trim();
  const name = byId('admin-name').value.trim();
  const flags = byId('admin-flags').value.trim();
  if (!identity) {
    message('admins-feedback', 'Enter a Steam2, Steam3, or SteamID64 identity.', 'error');
    byId('admin-identity').focus();
    return;
  }
  if (!flags) {
    message('admins-feedback', 'Enter SourceMod flags (for example 99:z).', 'error');
    byId('admin-flags').focus();
    return;
  }
  mutateAdmin(
    { action: 'upsert', identity, name, flags },
    `Saving ${name || identity}\u2026`,
    'Admin saved.',
    { clearManual: true }
  );
});
byId('workshop-form').addEventListener('submit', submitWorkshop);
byId('map-filter').addEventListener('input', () => {
  renderMaps();
  updateButtons();
});
byId('map-category').addEventListener('change', () => {
  renderMaps();
  updateButtons();
});
window.addEventListener('hashchange', showView);
byId('download-details-toggle').addEventListener('click', () => {
  setDownloadDetailsOpen(byId('download-details').hidden);
});
for (const link of document.querySelectorAll('.download-status a[href="#maps"]')) {
  link.addEventListener('click', () => setDownloadDetailsOpen(false));
}
document.addEventListener('click', event => {
  const popover = byId('download-details');
  if (!popover.hidden && !event.target.closest('.download-status')) {
    setDownloadDetailsOpen(false);
  }
});
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && !byId('download-details').hidden) {
    event.preventDefault();
    setDownloadDetailsOpen(false, { restoreFocus: true });
  }
});
window.addEventListener('pagehide', () => {
  workshopSource?.close();
  workshopSource = undefined;
  eventsSource?.close();
  eventsSource = undefined;
});
window.addEventListener('pageshow', () => {
  connectWorkshop();
  connectEvents();
});

function connectEvents() {
  if (eventsSource) return;
  eventsSource = new EventSource('/api/events');
  eventsSource.addEventListener('open', () => {
    errors.status = null;
    renderStatus();
    updateButtons();
    if (data.maps || view === 'maps') refresh('maps');
    if (view === 'server') refresh('server/stats');
  });
  eventsSource.addEventListener('error', () => {
    errors.status = 'Event stream disconnected. Reconnecting\u2026';
    renderStatus();
    updateButtons();
    if (commandExecuting) message('command-feedback', 'Console stream disconnected. Waiting for the execution request to finish\u2026', 'wait');
  });
  eventsSource.addEventListener('status', event => {
    errors.status = null;
    data.status = JSON.parse(event.data);
    const nextFingerprint = statusFingerprint(data.status);
    const changed = nextFingerprint !== lastStatusFingerprint;
    lastStatusFingerprint = nextFingerprint;
    renderStatus();
    updateButtons();
    if (view === 'server' && changed) load('server/stats');
  });
  eventsSource.addEventListener('logs', event => {
    const payload = JSON.parse(event.data);
    errors.logs = null;
    data.logs = { lines: Array.isArray(payload.lines) ? payload.lines : [] };
    renderLogs();
  });
  eventsSource.addEventListener('log', event => {
    const payload = JSON.parse(event.data);
    if (typeof payload.line !== 'string') return;
    if (!data.logs) data.logs = { lines: [] };
    data.logs.lines.push(payload.line);
    if (data.logs.lines.length > 1000) data.logs.lines.splice(0, data.logs.lines.length - 1000);
    errors.logs = null;
    renderLogs();
  });
  eventsSource.addEventListener('mods', () => {
    load('mods');
    if (data.maps || view === 'maps') refresh('maps');
    if (view === 'server') refresh('server/stats');
  });
}

async function sendConsoleCommand(rawCommand, feedbackId, inputEl) {
  const command = rawCommand.trim();
  if (!command || commandExecuting) return;
  if (commandHistory[commandHistory.length - 1] !== command) commandHistory.push(command);
  historyIndex = commandHistory.length;
  message(feedbackId, `Sending: ${command}\u2026`, 'wait');
  try {
    await api('console', { command });
    message(feedbackId, `Sent: ${command}`);
    if (inputEl) inputEl.value = '';
  } catch (error) {
    message(feedbackId, errorText(error), 'error');
  }
}

byId('console-form').addEventListener('submit', event => {
  event.preventDefault();
  const input = byId('console-input');
  sendConsoleCommand(input.value, 'console-feedback', input);
});
byId('console-input').addEventListener('keydown', event => {
  if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
  if (!commandHistory.length) return;
  event.preventDefault();
  if (event.key === 'ArrowUp') {
    historyIndex = Math.max(0, historyIndex === -1 ? commandHistory.length - 1 : historyIndex - 1);
  } else {
    historyIndex = Math.min(commandHistory.length, historyIndex + 1);
  }
  event.target.value = historyIndex < commandHistory.length ? commandHistory[historyIndex] : '';
});
for (const chip of document.querySelectorAll('.chip')) {
  chip.addEventListener('click', () => {
    const input = byId('console-input');
    input.value = chip.textContent;
    sendConsoleCommand(input.value, 'console-feedback', input);
  });
}
for (const prefix of ['console', 'commands-console']) {
  const other = prefix === 'console' ? 'commands-console' : 'console';
  byId(`${prefix}-filter`).addEventListener('input', event => {
    byId(`${other}-filter`).value = event.target.value;
    renderLogs();
  });
  byId(`${prefix}-autoscroll`).addEventListener('change', event => {
    byId(`${other}-autoscroll`).checked = event.target.checked;
    if (event.target.checked) {
      for (const name of ['console', 'commands-console']) {
        const scroll = byId(`${name}-scroll`);
        scroll.scrollTop = scroll.scrollHeight;
      }
    }
  });
  byId(`${prefix}-clear`).addEventListener('click', () => {
    data.logs = { lines: [] };
    renderLogs();
  });
}
byId('commands-filter-toggle').addEventListener('click', event => {
  const expanded = event.currentTarget.getAttribute('aria-expanded') !== 'true';
  event.currentTarget.setAttribute('aria-expanded', String(expanded));
  if (expanded) byId('commands-console-filter').focus();
});


// --- Commands view ---
const COMMAND_CATEGORIES = ['All', 'Player Actions', 'Fun & Combat', 'Server Admin', 'Plugins'];
const PLAYER_TARGETS = [
  { value: '@me', label: '@me (Self)' },
  { value: '@all', label: '@all (All players)' },
  { value: '@survivors', label: '@survivors (All survivors)' },
  { value: '@infected', label: '@infected (All infected)' },
  { value: '@bots', label: '@bots (All bots)' },
  { value: '@alive', label: '@alive (Alive players)' },
  { value: '@dead', label: '@dead (Dead players)' }
];
const COLOR_PRESETS = [
  { label: 'Red', value: '255 0 0 255', css: 'rgb(255, 0, 0)' },
  { label: 'Blue', value: '0 0 255 255', css: 'rgb(0, 0, 255)' },
  { label: 'Green', value: '0 255 0 255', css: 'rgb(0, 255, 0)' },
  { label: 'Yellow', value: '255 255 0 255', css: 'rgb(255, 255, 0)' },
  { label: 'White', value: '255 255 255 255', css: 'rgb(255, 255, 255)' },
  { label: 'Black', value: '0 0 0 255', css: 'rgb(0, 0, 0)' }
];

let selectedCommand = null;
let commandCategory = 'All';
let commandSearch = '';
let commandExecuting = false;
let mobileCommandExpanded = false;
const mobileCommands = matchMedia('(max-width: 48rem)');
const commandDrafts = new Map();

function saveCommandDraft() {
  if (selectedCommand) commandDrafts.set(selectedCommand.name, new FormData(byId('command-form')));
}

function categorizeCommand(cmd) {
  if (cmd.category && COMMAND_CATEGORIES.includes(cmd.category)) return cmd.category;
  const hay = `${cmd.name || ''} ${cmd.description || ''}`.toLowerCase();
  if (/\b(hp|health|slay|slap|kick|ban|mute|gag|silence|teleport|tp|bring|goto|revive|respawn|give|weapon|ammo|freeze|burn|drug|blind|beacon|team|swap|spec)\b/.test(hay)) {
    return 'Player Actions';
  }
  if (/\b(fun|god|noclip|gravity|speed|color|glow|size|scale|spawn|witch|tank|hunter|smoker|boomer|charger|spitter|jockey|zombie|horde|panic|fire|explode|rocket|timebomb|firebomb)\b/.test(hay)) {
    return 'Fun & Combat';
  }
  if (/\b(admin|map|changelevel|cvar|rcon|exec|unban|who|plugins|reload|restart|quit|say|csay|hsay|msay|tsay|vote|cancelvote)\b/.test(hay)) {
    return 'Server Admin';
  }
  return 'Plugins';
}

async function loadCommands() {
  await Promise.all([
    load('commands'),
    api('players').then(res => { data.players = res; }).catch(() => { data.players = { players: [] }; })
  ]);
  if (selectedCommand) {
    const updated = (data.commands?.commands || []).find(c => c.name === selectedCommand.name);
    if (updated) selectCommand(updated);
  }
}

async function refreshCommands() {
  try {
    await api('commands/refresh', {});
  } catch {
    // Proceed to reload catalog even if refresh endpoint is unavailable
  }
  await loadCommands();
}

function renderCommands() {
  const catContainer = byId('commands-categories');
  const listContainer = byId('commands-list');
  const executor = byId('commands-executor');
  const focused = executor.contains(document.activeElement) ? document.activeElement : null;
  const selection = focused && typeof focused.selectionStart === 'number'
    ? [focused.selectionStart, focused.selectionEnd, focused.selectionDirection] : null;
  byId('commands-executor-home').append(executor);
  executor.hidden = mobileCommands.matches;
  if (!catContainer || !listContainer) return;

  catContainer.replaceChildren(...COMMAND_CATEGORIES.map(cat => {
    const btn = node('button', cat, 'commands-cat-pill');
    btn.type = 'button';
    btn.setAttribute('role', 'tab');
    btn.setAttribute('aria-selected', String(cat === commandCategory));
    btn.addEventListener('click', () => {
      commandCategory = cat;
      renderCommands();
    });
    return btn;
  }));

  if (errors.commands && !data.commands) {
    const err = node('p', errors.commands, 'empty');
    err.dataset.tone = 'error';
    listContainer.replaceChildren(err);
    return;
  }

  const payload = data.commands;
  if (!payload) {
    listContainer.replaceChildren(node('p', 'Loading commands\u2026', 'empty'));
    return;
  }

  const allCommands = payload.commands || [];
  const q = commandSearch.trim().toLowerCase();
  const filtered = allCommands.filter(cmd => {
    if (commandCategory !== 'All' && categorizeCommand(cmd) !== commandCategory) return false;
    if (!q) return true;
    return `${cmd.name || ''} ${cmd.description || ''} ${cmd.plugin || ''} ${cmd.flag_letters || ''}`.toLowerCase().includes(q);
  });

  if (!filtered.length) {
    const msg = allCommands.length
      ? 'No commands match your filter.'
      : (payload.available === false ? 'Command catalog unavailable while the game server is offline.' : 'No commands found.');
    listContainer.replaceChildren(node('p', msg, 'empty'));
    return;
  }

  const items = filtered.map((cmd, index) => {
    const item = node('div', undefined, 'command-entry');
    const btn = node('button', undefined, 'command-item');
    btn.type = 'button';
    btn.dataset.command = cmd.name;
    const selected = selectedCommand?.name === cmd.name;
    if (mobileCommands.matches) {
      btn.setAttribute('aria-expanded', String(selected && mobileCommandExpanded));
      btn.setAttribute('aria-controls', `command-panel-${index}`);
    } else {
      btn.setAttribute('aria-pressed', String(selected));
    }

    const top = node('div', undefined, 'command-item-top');
    top.append(node('span', cmd.name, 'command-item-name'));
    if (cmd.flag_letters) {
      top.append(node('span', `flag: ${cmd.flag_letters}`, 'badge-flag'));
    }
    btn.append(top);

    if (cmd.description) {
      btn.append(node('span', cmd.description, 'command-item-desc'));
    }
    if (cmd.plugin) {
      const meta = node('div', undefined, 'command-item-meta');
      meta.append(node('span', cmd.plugin, 'badge-plugin'));
      btn.append(meta);
    }
    btn.addEventListener('click', () => {
      if (mobileCommands.matches && selected && mobileCommandExpanded) {
        mobileCommandExpanded = false;
        renderCommands();
      } else {
        mobileCommandExpanded = true;
        selectCommand(cmd);
      }
      const replacement = Array.from(listContainer.querySelectorAll('.command-item'))
        .find(button => button.dataset.command === cmd.name);
      replacement?.focus({ preventScroll: true });
    });
    item.append(btn);
    if (mobileCommands.matches) {
      const panel = node('div', undefined, 'command-accordion-panel');
      panel.id = `command-panel-${index}`;
      panel.hidden = !(selected && mobileCommandExpanded);
      if (!panel.hidden) {
        executor.hidden = false;
        panel.append(executor);
      }
      item.append(panel);
    }
    return item;
  });

  listContainer.replaceChildren(...items);
  if (focused && focused.isConnected && !executor.hidden) {
    focused.focus({ preventScroll: true });
    if (selection) focused.setSelectionRange(...selection);
  }
}

function buildPlayerSelect(param) {
  const select = document.createElement('select');
  select.name = param.name;
  select.id = `cmd-param-${param.name}`;
  if (param.required) select.required = true;

  if (!param.required) {
    const emptyOpt = document.createElement('option');
    emptyOpt.value = '';
    emptyOpt.textContent = '-- Optional --';
    select.append(emptyOpt);
  }

  const targetsGroup = document.createElement('optgroup');
  targetsGroup.label = 'Common Targets';
  for (const t of PLAYER_TARGETS) {
    const opt = document.createElement('option');
    opt.value = t.value;
    opt.textContent = t.label;
    targetsGroup.append(opt);
  }
  select.append(targetsGroup);

  const players = data.players?.players || [];
  if (players.length) {
    const playersGroup = document.createElement('optgroup');
    playersGroup.label = 'Connected Players';
    for (const p of players) {
      const opt = document.createElement('option');
      opt.value = `#${p.userid}`;
      const team = p.team_name || (p.team === 2 ? 'Survivor' : p.team === 3 ? 'Infected' : 'Spectator');
      const hp = p.health !== undefined ? `${p.health}HP` : '';
      const botTag = p.bot ? ' [BOT]' : '';
      opt.textContent = `#${p.userid} ${p.name} (${team}${hp ? ` - ${hp}` : ''})${botTag}`;
      playersGroup.append(opt);
    }
    select.append(playersGroup);
  }

  if (param.default !== undefined && param.default !== null) {
    select.value = String(param.default);
  }
  return select;
}

function selectCommand(cmd) {
  saveCommandDraft();
  selectedCommand = cmd;
  byId('command-empty-prompt').hidden = true;
  byId('command-detail').hidden = false;
  text('command-name', cmd.name);
  text('command-description', cmd.description || 'No description provided.');

  const pluginEl = byId('command-plugin');
  pluginEl.hidden = !cmd.plugin;
  if (cmd.plugin) pluginEl.textContent = cmd.plugin;

  const flagEl = byId('command-flag');
  flagEl.hidden = !cmd.flag_letters;
  if (cmd.flag_letters) flagEl.textContent = `Flag: ${cmd.flag_letters}`;

  const fields = byId('command-param-fields');
  const params = Array.isArray(cmd.params) ? cmd.params : [];

  if (!params.length) {
    const wrap = node('div', undefined, 'command-param');
    const label = node('label', 'Arguments');
    label.setAttribute('for', 'cmd-param-raw_args');
    const input = document.createElement('input');
    input.type = 'text';
    input.id = 'cmd-param-raw_args';
    input.name = 'raw_args';
    input.placeholder = 'Arguments (optional)...';
    input.autocomplete = 'off';
    wrap.append(label, input);
    fields.replaceChildren(wrap);
  } else {
    const nodes = params.map(param => {
      const wrap = node('div', undefined, 'command-param');
      const label = node('label', param.label || param.name);
      label.setAttribute('for', `cmd-param-${param.name}`);
      if (param.required) {
        label.append(node('span', '*', 'param-req'));
      }
      wrap.append(label);

      if (param.type === 'player' || param.type === 'player_multi') {
        wrap.append(buildPlayerSelect(param));
      } else if (param.type === 'number') {
        const input = document.createElement('input');
        input.type = 'number';
        input.id = `cmd-param-${param.name}`;
        input.name = param.name;
        if (param.min !== undefined) input.min = String(param.min);
        if (param.max !== undefined) input.max = String(param.max);
        if (param.step !== undefined) input.step = String(param.step);
        if (param.default !== undefined && param.default !== null) input.value = String(param.default);
        if (param.required) input.required = true;
        wrap.append(input);
        if (param.min !== undefined || param.max !== undefined) {
          const bounds = [param.min !== undefined ? `min ${param.min}` : '', param.max !== undefined ? `max ${param.max}` : ''].filter(Boolean).join(', ');
          wrap.append(node('span', bounds, 'command-param-hint'));
        }
      } else if (param.type === 'enum' && Array.isArray(param.options)) {
        const select = document.createElement('select');
        select.id = `cmd-param-${param.name}`;
        select.name = param.name;
        if (param.required) select.required = true;
        for (const optVal of param.options) {
          const opt = document.createElement('option');
          if (typeof optVal === 'object' && optVal !== null) {
            opt.value = String(optVal.value);
            opt.textContent = optVal.label || String(optVal.value);
          } else {
            opt.value = String(optVal);
            opt.textContent = String(optVal);
          }
          select.append(opt);
        }
        if (param.default !== undefined && param.default !== null) select.value = String(param.default);
        wrap.append(select);
      } else if (param.type === 'color' || param.type === 'rgba') {
        const row = node('div', undefined, 'param-color-row');
        const chip = node('span', undefined, 'param-color-chip');
        const input = document.createElement('input');
        input.type = 'text';
        input.id = `cmd-param-${param.name}`;
        input.name = param.name;
        input.placeholder = 'R G B A (e.g. 255 0 0 255)';
        input.value = param.default !== undefined && param.default !== null ? String(param.default) : '255 255 255 255';
        if (param.required) input.required = true;

        const syncChip = () => {
          const parts = input.value.trim().split(/\s+/).map(Number);
          if (parts.length >= 3 && parts.slice(0, 3).every(n => !Number.isNaN(n))) {
            chip.style.background = `rgb(${parts[0]}, ${parts[1]}, ${parts[2]})`;
          }
        };
        syncChip();
        input.addEventListener('input', syncChip);
        row.append(chip, input);
        wrap.append(row);

        const presets = node('div', undefined, 'param-color-presets');
        for (const preset of COLOR_PRESETS) {
          const pBtn = node('button', preset.label, 'param-color-preset');
          pBtn.type = 'button';
          pBtn.addEventListener('click', () => {
            input.value = preset.value;
            syncChip();
            updateCommandPreview();
          });
          presets.append(pBtn);
        }
        wrap.append(presets);
      } else {
        const input = document.createElement('input');
        input.type = 'text';
        input.id = `cmd-param-${param.name}`;
        input.name = param.name;
        input.placeholder = param.placeholder || `Enter ${param.label || param.name}...`;
        if (param.default !== undefined && param.default !== null) input.value = String(param.default);
        if (param.required) input.required = true;
        wrap.append(input);
      }
      return wrap;
    });
    fields.replaceChildren(...nodes);
  }
  const draft = commandDrafts.get(cmd.name);
  if (draft) {
    for (const control of fields.querySelectorAll('input, select')) {
      if (draft.has(control.name)) {
        control.value = draft.get(control.name);
        control.dispatchEvent(new Event('input', { bubbles: true }));
      }
    }
  }

  renderCommands();
  updateCommandPreview();
}

function buildCommandArgs() {
  if (!selectedCommand) return '';
  const form = byId('command-form');
  const formData = new FormData(form);
  const params = Array.isArray(selectedCommand.params) ? selectedCommand.params : [];
  if (!params.length) {
    return String(formData.get('raw_args') || '').trim();
  }
  const parts = [];
  for (const param of params) {
    const raw = String(formData.get(param.name) || '').trim();
    if (!raw) continue;
    if (/\s/.test(raw) && !/^".*"$/.test(raw)) {
      parts.push(`"${raw}"`);
    } else {
      parts.push(raw);
    }
  }
  return parts.join(' ');
}

function updateCommandPreview() {
  if (!selectedCommand) return;
  const args = buildCommandArgs();
  text('command-preview', args ? `${selectedCommand.name} ${args}` : selectedCommand.name);
}

async function executeSelectedCommand(event) {
  event.preventDefault();
  if (!selectedCommand || commandExecuting || !running()) return;
  const args = buildCommandArgs();
  const fullCommand = args ? `${selectedCommand.name} ${args}` : selectedCommand.name;
  commandExecuting = true;
  updateButtons();
  message('command-feedback', `Waiting for the server to echo: ${fullCommand}\u2026`, 'wait');
  try {
    await api('commands/execute', { command: selectedCommand.name, args });
    message('command-feedback', `Server echoed: ${fullCommand}. Check the console for output; the echo does not confirm command success.`);
  } catch (error) {
    const detail = error.status === 504
      ? 'No matching server echo arrived within 5 seconds. Check the console before retrying.'
      : error.status === 409
        ? `${errorText(error)} Check whether the server is running or another command is still executing.`
        : error.name === 'TimeoutError' || error instanceof TypeError
          ? `${errorText(error)} The command outcome is unknown; check the console before retrying.`
          : errorText(error);
    message('command-feedback', detail, 'error');
  } finally {
    commandExecuting = false;
    updateButtons();
  }
}

byId('commands-search')?.addEventListener('input', event => {
  commandSearch = event.target.value;
  renderCommands();
});
mobileCommands.addEventListener('change', renderCommands);
byId('command-form')?.addEventListener('input', updateCommandPreview);
byId('command-form')?.addEventListener('change', updateCommandPreview);
byId('command-form')?.addEventListener('submit', executeSelectedCommand);
byId('command-copy')?.addEventListener('click', async () => {
  const cmdText = byId('command-preview').textContent;
  if (!cmdText) return;
  try {
    await navigator.clipboard.writeText(cmdText);
    message('command-feedback', 'Copied command to clipboard.');
  } catch {
    message('command-feedback', 'Could not copy to clipboard.', 'error');
  }
});

showView();
connectWorkshop();
connectEvents();
