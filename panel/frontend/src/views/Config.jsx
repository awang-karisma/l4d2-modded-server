import { createEffect, createMemo, createSignal, For, Show, untrack } from 'solid-js';
import { createStore } from 'solid-js/store';
import { errorText } from '../panel';

const names = ['hostname','sv_region','sv_steamgroup','sv_steamgroup_exclusive','z_difficulty','sv_gametypes','sv_consistency','sv_allow_lobby_connect_only','sv_cheats','sv_alltalk','sv_voiceenable','sv_logbans','sv_logecho','sv_logfile','sv_log_onefile'];
const presets = new Set(['99:z','50:abcdefghijkmn','20:bcdfgjk']);
const number = new Intl.NumberFormat();
const lastSeen = new Intl.DateTimeFormat(undefined, { month:'short', day:'numeric', hour:'2-digit', minute:'2-digit' });
function sourceInfo(source) {
  const key = String(source || '').toLowerCase();
  if (key === 'panel') return {label:'Panel', tone:'panel'};
  if (key === 'env' || key === 'sm_admins') return {label:'SM_ADMINS', tone:'env'};
  if (key === 'file' || key === 'admins_simple.ini') return {label:'admins_simple.ini', tone:'file'};
  return {label:source || 'External', tone:'env'};
}
function seen(timestamp) {
  if (!timestamp || timestamp <= 0) return '';
  const date = new Date(timestamp > 1e12 ? timestamp : timestamp * 1000);
  return Number.isNaN(date.getTime()) ? '' : lastSeen.format(date);
}

export default function Config(props) {
  const p = props.panel;
  const initialPublicSettings = { enabled: false, panel_host: '', public_host: '', scheme: 'http', motd_http_host: '' };
  const [publicSettings, setPublicSettings] = createSignal({ ...initialPublicSettings });
  const [savedPublicSettings, setSavedPublicSettings] = createSignal(null);
  const [publicSettingsLoading, setPublicSettingsLoading] = createSignal(false);
  const [publicSettingsBusy, setPublicSettingsBusy] = createSignal(false);
  const [publicSettingsError, setPublicSettingsError] = createSignal('');
  const [publicSettingsFeedback, setPublicSettingsFeedback] = createSignal('');
  const [publicSettingsTone, setPublicSettingsTone] = createSignal('');
  let publicSettingsLoaded = false;

  function loadPublicSettings() {
    if (publicSettingsLoading()) return;
    setPublicSettingsLoading(true);
    setPublicSettingsError('');
    p.api('public-settings').then(value => {
      const settings = { enabled: !!value.enabled, panel_host: value.panel_host || '', public_host: value.public_host || '', scheme: value.scheme === 'http' ? 'http' : 'https', motd_http_host: value.motd_http_host || '' };
      setPublicSettings(settings);
      setSavedPublicSettings(settings);
      publicSettingsLoaded = true;
    }).catch(error => setPublicSettingsError(errorText(error))).finally(() => setPublicSettingsLoading(false));
  }

  createEffect(() => {
    if (props.active() && !publicSettingsLoaded) loadPublicSettings();
  });

  function changePublicSetting(key, value) {
    setPublicSettings(current => ({ ...current, [key]: value }));
    setPublicSettingsFeedback('');
    setPublicSettingsTone('');
  }

  async function savePublicSettings(event) {
    event.preventDefault();
    if (publicSettingsBusy() || publicSettingsLoading()) return;
    const settings = publicSettings();
    const panelHost = settings.panel_host.trim();
    const publicHost = settings.public_host.trim();
    const motdHttpHost = settings.motd_http_host.trim();
    if (settings.enabled && (!panelHost || !publicHost)) {
      setPublicSettingsFeedback('Enter both the panel hostname and public hostname before enabling the public leaderboard.');
      setPublicSettingsTone('error');
      return;
    }
    if ([panelHost, publicHost, motdHttpHost].some(host => host && (host.includes('://') || /[/?#@\\%\s]/.test(host)))) {
      setPublicSettingsFeedback('Enter hostnames as authorities only (for example, host.example.com or host.example.com:8080), without a scheme or path.');
      setPublicSettingsTone('error');
      return;
    }
    if (settings.enabled && panelHost.toLowerCase() === publicHost.toLowerCase()) {
      setPublicSettingsFeedback('Panel and public hostnames must be different.');
      setPublicSettingsTone('error');
      return;
    }
    if (motdHttpHost && panelHost && motdHttpHost.toLowerCase() === panelHost.toLowerCase()) {
      setPublicSettingsFeedback('MOTD HTTP hostname must be different from the panel hostname.');
      setPublicSettingsTone('error');
      return;
    }
    const payload = { ...settings, panel_host: panelHost, public_host: publicHost, motd_http_host: motdHttpHost };
    setPublicSettingsBusy(true);
    setPublicSettingsFeedback('Saving public leaderboard settings…');
    setPublicSettingsTone('wait');
    try {
      const saved = await p.api('public-settings', payload);
      const result = { enabled: !!saved.enabled, panel_host: saved.panel_host || '', public_host: saved.public_host || '', scheme: saved.scheme === 'http' ? 'http' : 'https', motd_http_host: saved.motd_http_host || '' };
      setPublicSettings(result);
      setSavedPublicSettings(result);
      publicSettingsLoaded = true;
      setPublicSettingsFeedback('Public leaderboard settings saved. Host routing takes effect immediately; MOTD changes take effect after the next game server restart.');
      setPublicSettingsTone('');
    } catch (error) {
      setPublicSettingsFeedback(errorText(error));
      setPublicSettingsTone('error');
    } finally {
      setPublicSettingsBusy(false);
    }
  }

  const trimmedPanelHost = () => publicSettings().panel_host.trim();
  const trimmedPublicHost = () => publicSettings().public_host.trim();
  const trimmedMotdHost = () => publicSettings().motd_http_host.trim();
  const publicShareURL = () => trimmedPublicHost() ? `${publicSettings().scheme}://${trimmedPublicHost()}/` : '';
  const motdURL = () => trimmedMotdHost() ? `http://${trimmedMotdHost()}/` : publicShareURL();
  const motdUsesHTTPS = () => !trimmedMotdHost() && !!trimmedPublicHost() && publicSettings().scheme === 'https';
  const motdSameAsPanel = () => !!trimmedMotdHost() && !!trimmedPanelHost() && trimmedMotdHost().toLowerCase() === trimmedPanelHost().toLowerCase();

  const [launchArgs, setLaunchArgs] = createSignal('');
  const [savedLaunchArgs, setSavedLaunchArgs] = createSignal('');
  const [launchArgsLoading, setLaunchArgsLoading] = createSignal(false);
  const [launchArgsBusy, setLaunchArgsBusy] = createSignal(false);
  const [launchArgsLoaded, setLaunchArgsLoaded] = createSignal(false);
  const [launchArgsError, setLaunchArgsError] = createSignal('');
  const [launchArgsFeedback, setLaunchArgsFeedback] = createSignal('');
  const [launchArgsTone, setLaunchArgsTone] = createSignal('');

  function loadLaunchArgs() {
    if (launchArgsLoading()) return;
    setLaunchArgsLoading(true);
    setLaunchArgsError('');
    p.api('launch-args').then(value => {
      const args = value.extra_args || '';
      setLaunchArgs(args);
      setSavedLaunchArgs(args);
      setLaunchArgsLoaded(true);
    }).catch(error => setLaunchArgsError(errorText(error))).finally(() => setLaunchArgsLoading(false));
  }

  createEffect(() => { if (props.active() && !launchArgsLoaded()) loadLaunchArgs(); });

  async function saveLaunchArgs(event) {
    event.preventDefault();
    if (launchArgsBusy() || launchArgsLoading()) return;
    setLaunchArgsBusy(true);
    setLaunchArgsFeedback('Saving launch arguments…');
    setLaunchArgsTone('wait');
    try {
      const saved = await p.api('launch-args', { extra_args: launchArgs() }, 'PUT');
      const args = saved.extra_args || '';
      setLaunchArgs(args);
      setSavedLaunchArgs(args);
      setLaunchArgsFeedback('Launch arguments saved. Changes take effect after the next game server restart.');
      setLaunchArgsTone('');
    } catch (error) {
      setLaunchArgsFeedback(errorText(error));
      setLaunchArgsTone('error');
    } finally { setLaunchArgsBusy(false); }
  }

  function changeLaunchArgs(value) {
    setLaunchArgs(value);
    setLaunchArgsFeedback('');
    setLaunchArgsTone('');
  }

  const launchArgsChanged = () => launchArgs() !== savedLaunchArgs();

  const [draft, setDraft] = createStore({});
  const [edited, setEdited] = createSignal(new Set());
  const [configBusy, setConfigBusy] = createSignal(false);
  const [configFeedback, setConfigFeedback] = createSignal(''); const [configTone, setConfigTone] = createSignal('');
  const [adminsBusy, setAdminsBusy] = createSignal(false);
  const [adminsFeedback, setAdminsFeedback] = createSignal(''); const [adminsTone, setAdminsTone] = createSignal('');
  const [editing, setEditing] = createSignal(null); const [identity, setIdentity] = createSignal(''); const [name, setName] = createSignal(''); const [flags, setFlags] = createSignal('99:z'); const [filter, setFilter] = createSignal('');
  let flagInput; let identityInput;
  const config = () => p.data.config;
  const admins = () => p.data.admins;
  const configReady = () => !!config() && !p.errors.config && !configBusy() && !p.loading.config;
  const bridgeReady = () => configReady() && ['ready','error'].includes(config().bridge);
  const disabled = () => adminsBusy() || p.loading.admins;
  createEffect(() => { if (props.active()) { p.load('config'); p.load('admins'); } });
  createEffect(() => {
    const values = config()?.values;
    if (!values) return;
    const saved = { ...values };
    untrack(() => {
      for (const key of new Set([...names, ...Object.keys(draft), ...Object.keys(saved)])) if (!edited().has(key)) setDraft(key, saved[key] ?? '');
    });
  });
  function change(key, value) {
    setDraft(key, value);
    const next = new Set(edited());
    if (value === (config()?.values?.[key] ?? '')) next.delete(key); else next.add(key);
    setEdited(next);
  }
  async function configAction(action) {
    if (configBusy() || p.errors.config || p.loading.config) return;
    if (action === 'pull' && edited().size && !confirm('Pulling live values will discard your unsaved edits. Continue?')) return;
    setConfigBusy(true); setConfigFeedback(({save:'Saving desired values…',push:'Pushing saved values…',pull:'Pulling live values…'})[action]); setConfigTone('wait');
    try {
      const values = { ...(config()?.values || {}) }; for (const key of edited()) values[key] = draft[key];
      await p.api(action === 'save' ? 'config' : `config/${action}`, action === 'save' ? { values } : {});
      if (action !== 'push') setEdited(new Set());
      setConfigFeedback(({save:'Desired values saved. Push saved to send them to the server.',push:'Saved values sent to the bridge.',pull:'Live values pulled.'})[action]); setConfigTone('');
      await p.refresh('config');
    } catch (error) { setConfigFeedback(errorText(error)); setConfigTone('error'); if (action !== 'save') await p.refresh('config'); }
    finally { setConfigBusy(false); }
  }
  function reset(resetFlags = false) { setEditing(null); setIdentity(''); setName(''); if (resetFlags) setFlags('99:z'); }
  function edit(admin) { setEditing(admin.steam2 || admin.steam_id || ''); setIdentity(admin.steam2 || admin.steam_id || ''); setName(admin.name || ''); setFlags(admin.flags || '99:z'); flagInput?.focus(); }
  async function mutate(payload, waiting, success, clearManual = false) {
    if (adminsBusy()) return;
    setAdminsBusy(true); setAdminsFeedback(waiting); setAdminsTone('wait');
    try {
      const result = await p.api('admins', payload);
      if (result && Array.isArray(result.admins)) { p.setPayload('admins', result); p.setErrors('admins', undefined); } else await p.refresh('admins');
      if (clearManual || (editing() && editing().toUpperCase() === String(payload.identity || '').trim().toUpperCase())) reset();
      setAdminsFeedback(result?.message || success); setAdminsTone('');
    } catch (error) { setAdminsFeedback(errorText(error)); setAdminsTone('error'); }
    finally { setAdminsBusy(false); }
  }
  function assign(id, label) {
    const value = flags().trim();
    if (!value) { setAdminsFeedback('Enter SourceMod flags (for example 99:z).'); setAdminsTone('error'); flagInput?.focus(); return; }
    mutate({action:'upsert',identity:id,name:label || '',flags:value}, `Saving ${label || id}…`, 'Admin saved.');
  }
  function submit(event) {
    event.preventDefault();
    const id = identity().trim(); const value = flags().trim();
    if (!id) { setAdminsFeedback('Enter a Steam2, Steam3, or SteamID64 identity.'); setAdminsTone('error'); identityInput?.focus(); return; }
    if (!value) { setAdminsFeedback('Enter SourceMod flags (for example 99:z).'); setAdminsTone('error'); flagInput?.focus(); return; }
    mutate({action:'upsert',identity:id,name:name().trim(),flags:value}, `Saving ${name().trim() || id}…`, 'Admin saved.', true);
  }
  const lookup = createMemo(() => {
    const map = new Map();
    for (const admin of admins()?.admins || []) for (const raw of [admin.steam2,admin.steam_id]) {
      const key = String(raw || '').trim().toUpperCase(); if (!key) continue;
      const prev = map.get(key); if (!prev || (prev.editable && !admin.editable)) map.set(key, admin);
    }
    return map;
  });
  const matched = player => [player.steam2, player.steam_id].map(raw => lookup().get(String(raw || '').trim().toUpperCase())).find(Boolean);
  const history = () => admins()?.history || [];
  const filtered = createMemo(() => { const q = filter().trim().toLowerCase(); return q ? history().filter(entry => `${entry.name || ''} ${entry.steam2 || ''} ${entry.steam_id || ''}`.toLowerCase().includes(q)) : history(); });
  function PickerAction(props) {
    return <div class="admins-picker-action"><Show when={props.identity} fallback={<button type="button" disabled>Authorizing SteamID…</button>}><Show when={!props.match || props.match.editable} fallback={<span class="admins-badge admins-badge-source" data-source={sourceInfo(props.match.source).tone}>Set via {sourceInfo(props.match.source).label}</span>}><button type="button" disabled={disabled()} onClick={() => assign(props.identity, props.label)}>{props.match ? 'Update' : 'Assign'}</button></Show></Show></div>;
  }
  const onlineMessage = () => !admins() ? p.errors.admins ? 'Online players unavailable until admin data loads.' : '' : !admins().server_running ? 'Start the server to pick from online players.' : !admins().players_available ? 'Player list unavailable until SourceMod bridge is ready.' : !admins().online?.length ? 'No human players currently online.' : '';
  const historyMessage = () => !admins() ? p.errors.admins ? 'Connected user history unavailable until admin data loads.' : '' : !history().length ? 'No connected player history recorded yet.' : !filtered().length ? 'No players match your filter.' : '';
  return <section id="view-config" aria-labelledby="title-config" hidden={!props.active()}>
    <header class="view-heading"><div><h1 id="title-config">Config</h1><p>Edit desired settings, then push the saved values to the running game.</p></div><button type="button" disabled={p.loading.config || configBusy() || publicSettingsLoading() || launchArgsLoading()} onClick={() => { p.load('config'); p.load('admins'); loadPublicSettings(); loadLaunchArgs(); }}>Refresh</button></header>
    <section class="public-settings" aria-labelledby="title-public-settings">
      <div class="admins-summary"><div><h2 id="title-public-settings">Public leaderboard</h2><p>Publish a separate, read-only leaderboard without exposing the management panel. Management access is always protected by your configured OIDC identity provider or the Basic Auth fallback (<code>PANEL_PASSWORD</code>, or the generated startup password). Keep the management panel behind an HTTPS reverse proxy and preserve the incoming <code>Host</code> header; in OIDC mode, the configured panel hostname must also match <code>PANEL_OIDC_ORIGIN</code>.</p></div></div>
      <Show when={publicSettingsLoading()}><p class="empty" role="status">Loading public leaderboard settings…</p></Show>
      <Show when={publicSettingsError()}><p class="empty" role="alert" data-tone="error">Public leaderboard settings unavailable: {publicSettingsError()} Refresh to retry.</p><button type="button" disabled={publicSettingsLoading()} onClick={loadPublicSettings}>Retry</button></Show>
      <Show when={!publicSettingsLoading() && !publicSettingsError()}>
        <form class="public-settings-form" onSubmit={savePublicSettings}>
          <label class="public-settings-toggle"><input type="checkbox" checked={publicSettings().enabled} disabled={publicSettingsBusy()} onChange={e => changePublicSetting('enabled', e.currentTarget.checked)} /><span><strong>Enable the public leaderboard</strong><small>Routing changes immediately when saved: panel requests must match the panel hostname, and leaderboard requests must match the public or MOTD HTTP hostname. Configure DNS and your reverse proxy first, then open this panel on the exact configured panel hostname and save there. To change the panel hostname after enabling, disable and save first, then update it and re-enable from the new hostname.</small></span></label>
          <div class="public-settings-fields">
            <div class="public-settings-field"><label for="panel-host">Panel hostname</label><input id="panel-host" type="text" autocomplete="url" placeholder="panel.example.com:8080" value={publicSettings().panel_host} disabled={publicSettingsBusy()} onInput={e => changePublicSetting('panel_host', e.currentTarget.value)} /><small>Exact HTTPS Host authority for the admin panel (hostname or IP, optional port, no scheme or path). Keep this host HTTPS-only.</small></div>
            <div class="public-settings-field"><label for="public-host">Public hostname</label><input id="public-host" type="text" autocomplete="url" placeholder="scores.example.com" value={publicSettings().public_host} disabled={publicSettingsBusy()} onInput={e => changePublicSetting('public_host', e.currentTarget.value)} /><small>Distinct DNS name or IP (optional port) for sharing the public leaderboard.</small></div>
            <div class="public-settings-field"><label for="public-scheme">Public URL scheme</label><select id="public-scheme" value={publicSettings().scheme} disabled={publicSettingsBusy()} onChange={e => changePublicSetting('scheme', e.currentTarget.value)}><option value="https">HTTPS</option><option value="http">HTTP</option></select><small>Scheme for the public sharing URL, and fallback for the in-game MOTD if no MOTD HTTP hostname is set.</small></div>
            <div class="public-settings-field"><label for="motd-http-host">MOTD HTTP hostname (optional)</label><input id="motd-http-host" type="text" autocomplete="url" placeholder="motd.example.com" value={publicSettings().motd_http_host} disabled={publicSettingsBusy()} onInput={e => changePublicSetting('motd_http_host', e.currentTarget.value)} /><small>Optional plain-HTTP authority for L4D2’s in-game MOTD (whose bundled legacy browser may not support modern TLS). Must differ from the panel hostname; may reuse the public hostname. Leave blank to keep the public URL above.</small></div>
          </div>
          <div class="public-motd-notes">
            <Show when={motdSameAsPanel()}><div class="public-motd-alert" role="alert" data-tone="error"><strong>MOTD HTTP hostname cannot match the panel hostname</strong><p>Choose a distinct hostname or port for the MOTD HTTP endpoint. Your reverse proxy’s HTTP listener must also reject the panel host and unknown Host headers and never forward the panel host over plain HTTP.</p></div></Show>
            <Show when={motdUsesHTTPS()}><div class="public-motd-alert" data-tone="warn"><strong>In-game MOTD uses HTTPS (may not load in L4D2)</strong><p>L4D2’s bundled legacy browser may not support modern TLS, and a bare <code>https://</code> MOTD URL may display as text. No silent downgrade is applied. To serve the in-game MOTD over HTTP while keeping your public share link on HTTPS, set an <strong>MOTD HTTP hostname</strong> above (or switch the public URL scheme to HTTP).</p></div></Show>
            <div class="public-motd-guidance"><strong>Reverse proxy &amp; HTTP security for in-game MOTD</strong><p>Configure a separate HTTP virtual host for the MOTD HTTP hostname (or serve the same public hostname over HTTP) with <strong>no redirect to HTTPS</strong>. Because the panel backend cannot verify TLS behind a proxy and <code>Host</code> headers can be forged, your proxy’s HTTP listener must reject the panel hostname and unknown hosts and never forward the panel host over plain HTTP. Plain HTTP is vulnerable to tampering—use it only for the read-only leaderboard, keep the management panel <strong>HTTPS-only</strong>, and never send panel credentials over HTTP.</p></div>
          </div>
          <Show when={publicSettings().enabled && motdURL()}><div class="public-motd"><div class="public-motd-urls"><div><strong>In-game MOTD URL</strong><code>{motdURL()}</code></div><Show when={trimmedMotdHost() && publicShareURL() && publicShareURL() !== motdURL()}><div><strong>Public sharing URL</strong><code>{publicShareURL()}</code></div></Show></div><p>The MOTD URL is written automatically to <code>l4d2-panel-motd.txt</code> and selected with <code>+motdfile</code>. Host routing updates immediately on save; MOTD changes take effect after the next game server restart. Your <code>config/motd.txt</code> remains untouched; disabling the leaderboard restores the original MOTD on restart.</p></div></Show>
          <div class="config-actions"><p class="feedback" role="status" data-tone={publicSettingsTone()}>{publicSettingsFeedback()}</p><div class="actions"><button type="submit" disabled={publicSettingsBusy() || publicSettingsLoading()}>{publicSettingsBusy() ? 'Saving…' : 'Save public settings'}</button></div></div>
        </form>
      </Show>
    </section>
 
    <div class="config-summary"><div><h2>Server configuration</h2><p>Saving writes desired values; it does not change the running game. sv_pure is startup-only and must be set in the server configuration before the server starts.</p></div><p class="config-bridge" role="status" data-tone={p.errors.config ? 'error' : config()?.bridge === 'ready' ? 'live' : config()?.bridge === 'error' ? 'error' : 'wait'}>{p.errors.config ? 'Bridge status unavailable' : !config() ? 'Checking bridge…' : ({ready:'Bridge ready',waiting:'Bridge waiting for server',offline:'Bridge offline',unavailable:'Bridge unavailable',error:'Bridge error'})[config().bridge] || 'Bridge unavailable'}</p></div>
    <p class="feedback" role="status" data-tone={configTone()}>{configFeedback()}</p><Show when={p.errors.config || !config() || config()?.error}><p class="empty" role="status" data-tone={p.errors.config || config()?.error ? 'error' : ''}>{p.errors.config ? `Configuration unavailable: ${p.errors.config} Refresh to retry.` : !config() ? 'Loading configuration…' : config().error}</p></Show>
    <Show when={config()}><form onSubmit={e => { e.preventDefault(); configAction('save'); }}><div class="config-table-heading" aria-hidden="true"><span>Setting</span><span>Desired value</span><span>Live value</span></div><div><For each={Object.keys(draft).sort()}>{key => <div class="config-row"><label for={`config-field-${key}`}>{key}</label><input type="text" name={key} id={`config-field-${key}`} autocomplete="off" disabled={!configReady()} value={draft[key]} onInput={e => change(key,e.currentTarget.value)} /><span class="config-live" aria-label={`Live value for ${key}: ${Object.hasOwn(config().live || {}, key) ? config().live[key] : 'Not reported'}`}>{Object.hasOwn(config().live || {}, key) ? config().live[key] : 'Not reported'}</span></div>}</For></div><div class="config-actions"><div><strong>{edited().size ? `${edited().size} unsaved ${edited().size === 1 ? 'change' : 'changes'}` : 'Saved values'}</strong><p>Push sends saved values, not unsaved edits. Pull reads values from the live server.</p></div><div class="actions"><button type="submit" class="primary" disabled={!configReady() || !edited().size}>Save desired</button><button type="button" disabled={!bridgeReady()} onClick={() => configAction('push')}>Push saved</button><button type="button" disabled={!bridgeReady()} onClick={() => configAction('pull')}>Pull live</button></div></div></form></Show>
    <section class="admins-section" aria-labelledby="title-admins"><div class="admins-summary"><div><h2 id="title-admins">SourceMod admins</h2><p>Assign panel-managed admins from online players, connected user history, or SteamID entry. Changes save immediately and reload live admins when the bridge is ready.</p></div><button type="button" disabled={disabled()} onClick={() => p.load('admins')}>Refresh</button></div><p class="feedback" role="status" data-tone={adminsTone()}>{adminsFeedback()}</p><Show when={admins()?.has_template_override}><p class="notice admins-override">config/admins_simple.ini is present and overrides matching SteamIDs.</p></Show>
      <div class="admins-configured"><div class="admins-subhead"><h3>Configured admins</h3><span class="annotation">{admins() ? `${(admins().admins || []).length} ${(admins().admins || []).length === 1 ? 'entry' : 'entries'}` : ''}</span></div><Show when={!admins() || !(admins().admins || []).length}><p class="empty" role="status" data-tone={p.errors.admins && !admins() ? 'error' : ''}>{p.errors.admins && !admins() ? `SourceMod admins unavailable: ${p.errors.admins} Refresh to retry.` : !admins() ? 'Loading admins…' : 'No SourceMod admins configured yet.'}</p></Show><Show when={admins()?.admins?.length}><ul class="admins-list"><For each={admins().admins}>{admin => <li class="admins-row"><div class="admins-row-main"><strong>{admin.name || admin.steam2 || admin.steam_id || 'Unknown'}</strong><Show when={admin.name && (admin.steam2 || admin.steam_id)} fallback={<Show when={!admin.name && admin.steam_id && admin.steam2}><small class="admins-steam">{admin.steam_id}</small></Show>}><small class="admins-steam">{admin.steam2 || admin.steam_id}</small></Show></div><div class="admins-row-badges"><span class="admins-badge admins-badge-flags">{admin.flags || '—'}</span><span class="admins-badge admins-badge-source" data-source={sourceInfo(admin.source).tone}>{sourceInfo(admin.source).label}</span></div><div class="admins-row-actions"><Show when={admin.editable && (admin.steam2 || admin.steam_id)} fallback={<span class="annotation">Read-only</span>}><button type="button" disabled={disabled()} onClick={() => edit(admin)}>Edit</button><button type="button" class="admins-remove" disabled={disabled()} onClick={() => mutate({action:'remove',identity:admin.steam2 || admin.steam_id}, `Removing ${admin.name || admin.steam2 || admin.steam_id}…`, 'Admin removed.')}>Remove</button></Show></div></li>}</For></ul></Show></div>
      <div class="admins-assign"><div class="admins-role-bar"><h3>Assign admin</h3><div class="admins-role-controls"><div class="admins-field"><label for="admin-role-preset">Role preset</label><select id="admin-role-preset" value={presets.has(flags().trim()) ? flags().trim() : 'custom'} onChange={e => { if (e.currentTarget.value !== 'custom') setFlags(e.currentTarget.value); else flagInput?.focus(); }}><option value="99:z">Root admin (99:z)</option><option value="50:abcdefghijkmn">Full admin (50:abcdefghijkmn)</option><option value="20:bcdfgjk">Moderator (20:bcdfgjk)</option><option value="custom">Custom flags</option></select></div><div class="admins-field"><label for="admin-flags">Flags</label><input ref={flagInput} id="admin-flags" type="text" autocomplete="off" spellcheck="false" placeholder="99:z" value={flags()} onInput={e => setFlags(e.currentTarget.value)} /></div></div></div>
      <div class="admins-pickers"><div class="admins-picker"><div class="admins-subhead"><h4>Online players</h4><span class="annotation">{admins()?.server_running && admins()?.players_available ? `${(admins().online || []).length} online` : ''}</span></div><Show when={onlineMessage()}><p class="empty">{onlineMessage()}</p></Show><Show when={admins()?.server_running && admins()?.players_available && admins()?.online?.length}><ul class="admins-picker-list"><For each={admins().online}>{player => <li class="admins-picker-item"><div class="admins-picker-info"><strong>{player.name || player.steam2 || 'Unknown player'}</strong><span class="admins-picker-meta">{[player.team_name, player.steam2 || 'Authorizing SteamID…', matched(player)?.editable ? `Panel (${matched(player).flags})` : ''].filter(Boolean).join(' · ')}</span></div><PickerAction identity={player.steam2 || ''} label={player.name || ''} match={matched(player)} /></li>}</For></ul></Show></div>
      <div class="admins-picker"><div class="admins-subhead"><h4>Connected user history</h4><span class="annotation">{admins() ? filter().trim() ? `${filtered().length} of ${history().length}` : `${history().length} ${history().length === 1 ? 'player' : 'players'}` : ''}</span></div><div class="admins-filter"><label class="visually-hidden" for="admins-history-filter">Filter connected user history</label><input id="admins-history-filter" type="search" placeholder="Filter by name or SteamID" autocomplete="off" spellcheck="false" value={filter()} onInput={e => setFilter(e.currentTarget.value)} /></div><Show when={historyMessage()}><p class="empty">{historyMessage()}</p></Show><Show when={filtered().length}><ul class="admins-picker-list"><For each={filtered()}>{entry => <li class="admins-picker-item"><div class="admins-picker-info"><strong>{entry.name || entry.steam2 || entry.steam_id || 'Unknown player'}</strong><span class="admins-picker-meta">{[entry.steam2 || entry.steam_id, `${number.format(entry.points || 0)} pts`, seen(entry.last_seen), matched(entry)?.editable ? `Panel (${matched(entry).flags})` : ''].filter(Boolean).join(' · ')}</span></div><PickerAction identity={entry.steam2 || entry.steam_id || ''} label={entry.name || ''} match={matched(entry)} /></li>}</For></ul></Show></div></div>
      <form class="admins-manual" novalidate onSubmit={submit}><div class="admins-subhead"><h4>Manual SteamID entry</h4><span class="annotation">{editing() ? `Editing ${name() || editing()}` : ''}</span></div><div class="admins-manual-fields"><div class="admins-field"><label for="admin-identity">SteamID</label><input ref={identityInput} id="admin-identity" type="text" placeholder="STEAM_1:0:12345, [U:1:24690], or 7656119..." autocomplete="off" spellcheck="false" value={identity()} onInput={e => setIdentity(e.currentTarget.value)} /></div><div class="admins-field"><label for="admin-name">Name label (optional)</label><input id="admin-name" type="text" placeholder="Display label" autocomplete="off" value={name()} onInput={e => setName(e.currentTarget.value)} /></div><div class="admins-manual-actions"><button type="submit" class="primary" disabled={disabled()}>{editing() ? 'Update admin' : 'Save admin'}</button><Show when={editing()}><button type="button" disabled={disabled()} onClick={() => { reset(true); setAdminsFeedback(''); }}>Cancel edit</button></Show></div></div></form></div>
    </section>
    <section class="public-settings launch-args-settings" aria-labelledby="title-launch-args">
      <div class="admins-summary"><div><h2 id="title-launch-args">Game launch arguments</h2><p>Add extra command-line arguments to the game server. These are saved persistently and applied the next time the game server starts.</p></div></div>
      <Show when={launchArgsLoading()}><p class="empty" role="status">Loading launch arguments…</p></Show>
      <Show when={launchArgsError()}><p class="empty" role="alert" data-tone="error">Launch arguments unavailable: {launchArgsError()} Refresh to retry.</p><button type="button" disabled={launchArgsLoading()} onClick={loadLaunchArgs}>Retry</button></Show>
      <Show when={!launchArgsLoading() && !launchArgsError()}>
        <form class="public-settings-form" onSubmit={saveLaunchArgs}>
          <div class="public-settings-field"><label for="game-launch-args">Extra arguments</label><textarea id="game-launch-args" rows="4" spellcheck="false" autocomplete="off" placeholder="-console -insecure" value={launchArgs()} disabled={launchArgsBusy()} onInput={e => changeLaunchArgs(e.currentTarget.value)} /><small>Enter arguments separated by whitespace (for example, -console -insecure). Quotes are not interpreted, so arguments containing spaces are not supported. Leave blank to remove all extra arguments.</small></div>
          <div class="config-actions"><p class="feedback" role="status" data-tone={launchArgsTone()}>{launchArgsFeedback()}</p><div class="actions"><button type="submit" disabled={launchArgsBusy() || !launchArgsChanged()}>{launchArgsBusy() ? 'Saving…' : 'Save launch arguments'}</button></div></div>
        </form>
      </Show>
    </section>
  </section>;
}
