import { createEffect, createMemo, createSignal, For, Show } from 'solid-js';

const number = new Intl.NumberFormat();
const dash = '—';
const fmt = value => number.format(value ?? 0);

function uptime(seconds) {
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  return [days && `${days}d`, hours && `${hours}h`, `${Math.floor((seconds % 3600) / 60)}m`, `${seconds % 60}s`].filter(Boolean).join(' ');
}

function engineUptime(minutes) {
  const total = Math.max(0, Math.floor(minutes));
  const days = Math.floor(total / 1440);
  const hours = Math.floor((total % 1440) / 60);
  return [days && `${days}d`, (hours || days) && `${hours}h`, `${total % 60}m`].filter(Boolean).join(' ');
}

function team(player) {
  return player.team_name || ({ 1: 'Spectator', 2: 'Survivor', 3: 'Infected' }[player.team] || dash);
}

function PlayerRow(props) {
  const spectator = () => props.player.team === 1 || team(props.player).toLowerCase() === 'spectator';
  const alive = () => props.source === 'bridge' && !spectator() && typeof props.player.alive === 'boolean' ? String(props.player.alive) : undefined;
  const state = () => props.source === 'bridge' && spectator() ? 'Spectating' : alive() ? (props.player.alive ? 'Alive' : 'Dead') : (props.player.state || dash);
  const health = () => alive() === 'false' ? '0' : alive() === 'true' && typeof props.player.health === 'number' ? `${fmt(props.player.health)} HP` : dash;
  return <tr>
    <td class="player-cell"><div class="player-name-row"><strong>{props.player.name || 'Unnamed player'}</strong><Show when={props.player.bot}><span class="player-bot-badge">Bot</span></Show></div><small>{props.player.steam2 || props.player.steam_id || (props.player.userid ? `UserID #${props.player.userid}` : dash)}</small></td>
    <td class="player-team" data-team={team(props.player) === dash ? undefined : team(props.player).toLowerCase()}>{team(props.player)}</td>
    <td class="player-status" data-alive={props.source === 'bridge' && spectator() ? 'spectator' : alive()}>{state()}</td>
    <td class="player-health" data-alive={health() === dash ? undefined : alive()}>{health()}</td>
    <td>{typeof props.player.ping === 'number' && props.player.ping > 0 ? `${fmt(props.player.ping)} ms` : dash}</td>
    <td>{props.player.connected || dash}</td>
  </tr>;
}

export default function Server(props) {
  const panel = props.panel;
  const [feedback, setFeedback] = createSignal('');
  const [tone, setTone] = createSignal('');
  const status = () => panel.errors.status ? null : panel.data.status;
  const stats = () => panel.data['server/stats'];
  const totals = () => stats()?.totals;
  const running = () => status()?.state === 'running';
  const live = () => status()?.query_reachable;
  const starting = () => running() && !live() && status().uptime_seconds < 12;
  const phase = () => panel.errors.status ? 'Disconnected' : !status() ? 'Connecting' : ({ running: live() ? 'Online' : starting() ? 'Starting' : 'Query offline', restarting: 'Restarting', stopping: 'Stopping', stopped: 'Stopped', crashed: 'Game exited' }[status().state] || 'Connecting');
  const players = () => Array.isArray(stats()?.players) ? stats().players : [];
  const rosterRunning = () => (status() || stats()?.status)?.state === 'running';
  const available = () => Boolean(stats()?.players_available);
  const source = () => stats()?.players_source || 'none';
  const showPlayers = () => stats() && rosterRunning() && available() && players().length > 0;
  const rosterMessage = () => panel.errors['server/stats'] && !stats() ? `Server stats unavailable: ${panel.errors['server/stats']}` : !stats() ? 'Loading player roster…' : !rosterRunning() ? 'Server is not running. Start the server to inspect connected players.' : !available() ? 'Player list unavailable right now. Waiting for SourceMod bridge or RCON status.' : !players().length ? 'No players currently connected.' : '';
  const playerCount = () => !stats() && !panel.errors['server/stats'] ? 'Loading' : stats() && !rosterRunning() ? 'Offline' : stats() && !available() ? 'Unavailable' : stats() && !players().length ? '0 online' : stats() ? `${fmt(players().length)} online · ${fmt(players().filter(p => !p.bot).length)} human, ${fmt(players().filter(p => p.bot).length)} bot` : dash;
  const telemetry = createMemo(() => {
    const s = status();
    const have = s?.stats_available;
    return [
      ['Tick rate (FPS)', have && typeof s.fps === 'number' ? `${s.fps.toFixed(2)} fps` : dash],
      ['CPU usage', have && typeof s.cpu_percent === 'number' ? `${s.cpu_percent.toFixed(1)}%` : dash],
      ['Network in / out', have && typeof s.net_in_kbps === 'number' && typeof s.net_out_kbps === 'number' ? `${s.net_in_kbps.toFixed(1)} / ${s.net_out_kbps.toFixed(1)} KB/s` : dash],
      ['Connects', have && typeof s.connects === 'number' ? fmt(s.connects) : dash],
      ['Map changes', have && typeof s.map_changes === 'number' ? fmt(s.map_changes) : dash],
      ['Engine uptime', have && typeof s.engine_uptime_minutes === 'number' ? engineUptime(s.engine_uptime_minutes) : dash],
    ];
  });
  const action = name => {
    const waiting = { start: 'Starting the game…', stop: 'Waiting for the game to quit…', restart: 'Restarting the game…' };
    const success = { start: 'Game process started.', stop: 'Game process stopped.', restart: 'Game process restarted.' };
    panel.action('server', { action: name }, (message, t) => { setFeedback(message); setTone(t); }, waiting[name], success[name], ['status', 'server/stats']);
  };
  createEffect(() => { if (props.active()) panel.load('server/stats'); });
  return <section id="view-server" aria-labelledby="title-server" hidden={!props.active()}>
    <header class="view-heading"><div><h1 id="title-server">Server</h1><p>{status()?.server_name || (starting() ? 'Waiting for the game to answer.' : status()?.state === 'stopped' ? 'Start the game to open the server.' : status() ? 'Game process and live status' : 'Waiting for server status.')}</p></div><button type="button" disabled={panel.loading['server/stats']} onClick={() => panel.load('server/stats')}>Refresh</button></header>
    <div class="server-grid"><section class="map-panel" aria-labelledby="current-map-heading"><div class="map-sheet"><div class="map-title">{status()?.map || (starting() ? 'Starting game' : panel.errors.status ? 'Status unavailable' : status() ? 'No active map' : 'Checking status')}</div><h2 id="current-map-heading">Current map</h2></div>
      <dl class="telemetry"><div><dt>Process</dt><dd>{status()?.pid ? `PID ${status().pid}` : status() ? phase() : dash}</dd></div><div><dt>Players</dt><dd>{live() ? typeof status().humans === 'number' && typeof status().bots === 'number' ? `${status().players} / ${status().max_players} (${status().humans} human, ${status().bots} bot)` : `${status().players} / ${status().max_players}` : dash}</dd></div><div><dt>Uptime</dt><dd>{status()?.pid ? uptime(status().uptime_seconds) : dash}</dd></div><div><dt>Game query</dt><dd>{live() ? 'Reachable' : running() ? 'No reply' : dash}</dd></div><Show when={status()?.version?.trim()}><div><dt>Version</dt><dd>{status().version.trim()}</dd></div></Show></dl>
      <Show when={status()?.last_error}><p id="game-error" class="notice">{status().last_error}</p></Show><div class="actions" aria-label="Server controls"><button type="button" class="primary" disabled={panel.busy() || !['stopped', 'crashed'].includes(status()?.state)} onClick={() => action('start')}>Start</button><button type="button" disabled={panel.busy() || !running()} onClick={() => action('restart')}>Restart</button><button type="button" disabled={panel.busy() || !running()} onClick={() => action('stop')}>Stop</button></div><p class="feedback" role="status" data-tone={tone()}>{feedback()}</p></section>
      <div class="stats-panel"><section class="stats-group" aria-labelledby="engine-telemetry-heading"><header class="pane-heading"><h2 id="engine-telemetry-heading">Engine telemetry</h2><span class="annotation">{status()?.stats_available ? 'RCON stats' : panel.errors.status ? 'Status unavailable' : !status() ? 'Checking…' : running() ? 'Awaiting RCON stats' : phase()}</span></header><dl class="telemetry"><For each={telemetry()}>{row => <div><dt>{row[0]}</dt><dd>{row[1]}</dd></div>}</For></dl></section>
      <section class="stats-group" aria-labelledby="runtime-setup-heading"><header class="pane-heading"><h2 id="runtime-setup-heading">Runtime setup</h2></header><dl class="telemetry"><div><dt>Difficulty / mode</dt><dd>{[stats()?.config?.difficulty, stats()?.config?.gametypes].filter(Boolean).join(' · ') || dash}</dd></div><div><dt>Active mods</dt><dd>{stats()?.mods?.available ? `${fmt(stats().mods.enabled_addons)}/${fmt(stats().mods.total_addons)} add-ons · ${fmt(stats().mods.enabled_plugins)}/${fmt(stats().mods.total_plugins)} plugins` : dash}</dd></div><div><dt>SourceMod bridge</dt><dd>{({ ready: 'Ready', waiting: 'Waiting', offline: 'Offline', unavailable: 'Unavailable', error: 'Error' })[stats()?.config?.bridge] || dash}</dd></div></dl></section></div></div>
    <section class="online-players" aria-labelledby="online-players-heading"><header class="online-players-head"><h2 id="online-players-heading">Online players</h2><div class="online-players-meta"><span class="players-badge">{playerCount()}</span><span class="annotation">{rosterRunning() && available() ? source() === 'bridge' ? 'SourceMod bridge' : source() === 'rcon' ? 'RCON status' : '' : ''}</span></div></header><Show when={rosterMessage()}><p class="empty" role="status" data-tone={panel.errors['server/stats'] && !stats() ? 'error' : ''}>{rosterMessage()}</p></Show><Show when={showPlayers()}><p class="rank-hint">Scroll the table to see all columns.</p><div class="rank-scroll" tabindex="0" role="region" aria-label="Online players table"><table class="players-table"><caption class="visually-hidden">Currently connected players</caption><thead><tr><th scope="col">Player</th><th scope="col">Team</th><th scope="col">Status</th><th scope="col">Health</th><th scope="col">Ping</th><th scope="col">Connected</th></tr></thead><tbody><For each={players()}>{player => <PlayerRow player={player} source={source()} />}</For></tbody></table></div></Show></section>
    <section class="server-totals" aria-labelledby="server-totals-heading"><header class="online-players-head"><h2 id="server-totals-heading">Recorded totals</h2><span class="annotation">{panel.errors['server/stats'] && !stats() ? 'Unavailable' : !stats() ? 'Loading…' : !totals()?.available ? 'Database unavailable' : typeof totals().active_7d === 'number' ? `rankings.db · ${fmt(totals().active_7d)} active 7d` : 'rankings.db'}</span></header><dl class="telemetry telemetry-grid"><For each={[[ 'Tracked players', 'tracked_players' ], [ 'Total points', 'total_points' ], [ 'Common kills', 'total_common_kills' ], [ 'Special kills', 'total_special_kills' ], [ 'Headshots', 'total_headshots' ], [ 'Revives', 'total_revives' ], [ 'Campaigns finished', 'total_campaigns' ]]}>{row => <div><dt>{row[0]}</dt><dd>{totals()?.available ? row[1] === 'tracked_players' ? `${fmt(totals().tracked_players)} · ${fmt(totals().active_24h)} active 24h` : fmt(totals()[row[1]]) : dash}</dd></div>}</For></dl><Show when={totals()?.available && totals().dropped_events > 0}><p id="server-dropped-events" class="notice">{fmt(totals().dropped_events)} stats {totals().dropped_events === 1 ? 'event' : 'events'} dropped since dashboard start.</p></Show></section>
  </section>;
}
