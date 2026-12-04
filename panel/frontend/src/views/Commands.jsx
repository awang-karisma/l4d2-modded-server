import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, Switch, Match } from 'solid-js';
import { errorText } from '../panel';
import { ConsoleLog } from './Console';

const categories = ['All','Player Actions','Fun & Combat','Server Admin','Plugins'];
const targets = [['@me','@me (Self)'],['@all','@all (All players)'],['@survivors','@survivors (All survivors)'],['@infected','@infected (All infected)'],['@bots','@bots (All bots)'],['@alive','@alive (Alive players)'],['@dead','@dead (Dead players)']];
const colors = [['Red','255 0 0 255'],['Blue','0 0 255 255'],['Green','0 255 0 255'],['Yellow','255 255 0 255'],['White','255 255 255 255'],['Black','0 0 0 255']];
function category(cmd) {
  if (cmd.category && categories.includes(cmd.category)) return cmd.category;
  const hay = `${cmd.name || ''} ${cmd.description || ''}`.toLowerCase();
  if (/\b(hp|health|slay|slap|kick|ban|mute|gag|silence|teleport|tp|bring|goto|revive|respawn|give|weapon|ammo|freeze|burn|drug|blind|beacon|team|swap|spec)\b/.test(hay)) return 'Player Actions';
  if (/\b(fun|god|noclip|gravity|speed|color|glow|size|scale|spawn|witch|tank|hunter|smoker|boomer|charger|spitter|jockey|zombie|horde|panic|fire|explode|rocket|timebomb|firebomb)\b/.test(hay)) return 'Fun & Combat';
  if (/\b(admin|map|changelevel|cvar|rcon|exec|unban|who|plugins|reload|restart|quit|say|csay|hsay|msay|tsay|vote|cancelvote)\b/.test(hay)) return 'Server Admin';
  return 'Plugins';
}
function defaults(command) {
  const result = {};
  for (const param of command.params || []) {
    if (param.default !== undefined && param.default !== null) result[param.name] = String(param.default);
    else if (param.type === 'color' || param.type === 'rgba') result[param.name] = '255 255 255 255';
    else if ((param.type === 'player' || param.type === 'player_multi') && param.required) result[param.name] = '@me';
    else if (param.type === 'enum' && param.options?.length) result[param.name] = String(typeof param.options[0] === 'object' ? param.options[0].value : param.options[0]);
    else result[param.name] = '';
  }
  if (!command.params?.length) result.raw_args = '';
  return result;
}
export default function Commands(props) {
  const p = props.panel;
  const [selectedName, setSelectedName] = createSignal(''); const [cat, setCat] = createSignal('All'); const [search, setSearch] = createSignal('');
  const [mobile, setMobile] = createSignal(false); const [expanded, setExpanded] = createSignal(false);
  const [drafts, setDrafts] = createSignal({}); const [feedback, setFeedback] = createSignal(''); const [tone, setTone] = createSignal('');
  const selected = () => (p.data.commands?.commands || []).find(cmd => cmd.name === selectedName());
  const params = () => Array.isArray(selected()?.params) ? selected().params : [];
  const draft = () => drafts()[selectedName()] || {};
  const update = (key,value) => setDrafts(all => ({...all,[selectedName()]:{...(all[selectedName()] || {}),[key]:value}}));
  const args = () => !params().length ? String(draft().raw_args || '').trim() : params().map(param => String(draft()[param.name] || '').trim()).filter(Boolean).map(value => /\s/.test(value) && !/^".*"$/.test(value) ? `"${value}"` : value).join(' ');
  const preview = () => selected() ? `${selected().name}${args() ? ` ${args()}` : ''}` : '';
  const filtered = createMemo(() => { const q = search().trim().toLowerCase(); return (p.data.commands?.commands || []).filter(cmd => (cat() === 'All' || category(cmd) === cat()) && (!q || `${cmd.name || ''} ${cmd.description || ''} ${cmd.plugin || ''} ${cmd.flag_letters || ''}`.toLowerCase().includes(q))); });
  const listMessage = () => p.errors.commands && !p.data.commands ? p.errors.commands : !p.data.commands ? 'Loading commands…' : filtered().length ? '' : p.data.commands.commands?.length ? 'No commands match your filter.' : p.data.commands.available === false ? 'Command catalog unavailable while the game server is offline.' : 'No commands found.';
  async function load() { await Promise.all([p.load('commands'),p.api('players').then(result => p.setPayload('players',result)).catch(() => p.setPayload('players',{players:[]}))]); }
  async function refresh() { try { await p.api('commands/refresh', {}); } catch {} await load(); }
  function select(cmd) { if (!drafts()[cmd.name]) setDrafts(all => ({...all,[cmd.name]:defaults(cmd)})); setSelectedName(cmd.name); setExpanded(true); }
  async function execute(event) {
    event.preventDefault(); if (!selected() || p.commandExecuting() || !p.running()) return;
    const command = selected().name; const argumentsText = args(); const full = argumentsText ? `${command} ${argumentsText}` : command;
    p.setCommandExecuting(true); setFeedback(`Waiting for the server to echo: ${full}…`); setTone('wait');
    try { await p.api('commands/execute', {command,args:argumentsText}); setFeedback(`Server echoed: ${full}. Check the console for output; the echo does not confirm command success.`); setTone(''); }
    catch (error) { setFeedback(error.status === 504 ? 'No matching server echo arrived within 5 seconds. Check the console before retrying.' : error.status === 409 ? `${errorText(error)} Check whether the server is running or another command is still executing.` : error.name === 'TimeoutError' || error instanceof TypeError ? `${errorText(error)} The command outcome is unknown; check the console before retrying.` : errorText(error)); setTone('error'); }
    finally { p.setCommandExecuting(false); }
  }
  createEffect(() => { if (props.active()) { if (!p.data.logs) p.load('logs'); load(); } });
  createEffect(() => { if (p.errors.status && p.commandExecuting()) { setFeedback('Console stream disconnected. Waiting for the execution request to finish…'); setTone('wait'); } });
  onMount(() => { const mq = matchMedia('(max-width: 48rem)'); const update = () => setMobile(mq.matches); update(); mq.addEventListener('change',update); onCleanup(() => mq.removeEventListener('change',update)); });
  function Parameter(props) {
    const param = props.param;
    const value = () => draft()[param.name] ?? '';
    const field = { id:`cmd-param-${param.name}`, name:param.name, required:!!param.required };
    const rgb = () => { const parts = value().trim().split(/\s+/).map(Number); return parts.length >= 3 && parts.slice(0,3).every(n => !Number.isNaN(n)) ? `rgb(${parts[0]}, ${parts[1]}, ${parts[2]})` : undefined; };
    return <div class="command-param"><label for={field.id}>{param.label || param.name}<Show when={param.required}><span class="param-req">*</span></Show></label>
      <Switch fallback={<input {...field} type="text" placeholder={param.placeholder || `Enter ${param.label || param.name}...`} value={value()} onInput={e => update(param.name,e.currentTarget.value)} />}>
        <Match when={param.type === 'player' || param.type === 'player_multi'}><select {...field} value={value()} onChange={e => update(param.name,e.currentTarget.value)}><Show when={!param.required}><option value="">-- Optional --</option></Show><optgroup label="Common Targets"><For each={targets}>{target => <option value={target[0]}>{target[1]}</option>}</For></optgroup><Show when={p.data.players?.players?.length}><optgroup label="Connected Players"><For each={p.data.players.players}>{player => <option value={`#${player.userid}`}>#{player.userid} {player.name} ({player.team_name || (player.team === 2 ? 'Survivor' : player.team === 3 ? 'Infected' : 'Spectator')}{player.health !== undefined ? ` - ${player.health}HP` : ''}){player.bot ? ' [BOT]' : ''}</option>}</For></optgroup></Show></select></Match>
        <Match when={param.type === 'number'}><input {...field} type="number" min={param.min} max={param.max} step={param.step} value={value()} onInput={e => update(param.name,e.currentTarget.value)} /><Show when={param.min !== undefined || param.max !== undefined}><span class="command-param-hint">{[param.min !== undefined ? `min ${param.min}` : '',param.max !== undefined ? `max ${param.max}` : ''].filter(Boolean).join(', ')}</span></Show></Match>
        <Match when={param.type === 'enum' && Array.isArray(param.options)}><select {...field} value={value()} onChange={e => update(param.name,e.currentTarget.value)}><For each={param.options}>{option => <option value={String(typeof option === 'object' && option !== null ? option.value : option)}>{typeof option === 'object' && option !== null ? option.label || String(option.value) : String(option)}</option>}</For></select></Match>
        <Match when={param.type === 'color' || param.type === 'rgba'}><div class="param-color-row"><span class="param-color-chip" style={{background:rgb()}} /><input {...field} type="text" placeholder="R G B A (e.g. 255 0 0 255)" value={value()} onInput={e => update(param.name,e.currentTarget.value)} /></div><div class="param-color-presets"><For each={colors}>{color => <button type="button" class="param-color-preset" onClick={() => update(param.name,color[1])}>{color[0]}</button>}</For></div></Match>
      </Switch></div>;
  }
  function Executor() { return <div class="commands-executor" id="commands-executor"><Show when={selected()} fallback={<div class="command-empty-prompt"><p class="empty">Select a command from the catalog to configure arguments and execute.</p></div>}>{cmd => <div class="command-detail"><header class="command-detail-header"><h2>{cmd().name}</h2><div class="command-badges"><Show when={cmd().plugin}><span class="badge-plugin">{cmd().plugin}</span></Show><Show when={cmd().flag_letters}><span class="badge-flag">Flag: {cmd().flag_letters}</span></Show></div></header><p class="command-description">{cmd().description || 'No description provided.'}</p><form class="command-form" onSubmit={execute}><div class="command-param-fields"><Show when={params().length} fallback={<div class="command-param"><label for="cmd-param-raw_args">Arguments</label><input type="text" id="cmd-param-raw_args" name="raw_args" placeholder="Arguments (optional)..." autocomplete="off" value={draft().raw_args || ''} onInput={e => update('raw_args',e.currentTarget.value)} /></div>}><For each={params()}>{param => <Parameter param={param} />}</For></Show></div><div class="command-preview-wrap"><span class="command-preview-label">Preview</span><code class="command-preview">{preview()}</code></div><div class="command-actions"><button type="submit" class="primary" disabled={p.commandExecuting() || !p.running()}>Execute Command</button><button type="button" disabled={p.commandExecuting()} onClick={async () => { try { await navigator.clipboard.writeText(preview()); setFeedback('Copied command to clipboard.'); setTone(''); } catch { setFeedback('Could not copy to clipboard.'); setTone('error'); } }}>Copy</button></div></form></div>}</Show></div>; }
  return <section id="view-commands" aria-labelledby="title-commands" hidden={!props.active()}><header class="view-heading"><div><h1 id="title-commands">Commands</h1><p>Dynamic SourceMod and admin commands catalog and executor.</p></div><button type="button" disabled={p.loading.commands} onClick={refresh}>Refresh</button></header>
    <section class="commands-console" aria-labelledby="commands-console-heading"><header class="pane-heading"><h2 id="commands-console-heading">Live server console</h2></header><ConsoleLog panel={p} prefix="commands-console" active={props.active} commands /><p class="feedback" id="command-feedback" role="status" tabindex="0" data-tone={tone()}>{feedback()}</p></section>
    <div class="commands-layout"><div class="commands-catalog"><div class="commands-search-bar"><input type="search" placeholder="Search commands, descriptions, plugins, flags..." autocomplete="off" value={search()} onInput={e => setSearch(e.currentTarget.value)} /></div><div class="commands-categories" role="tablist" aria-label="Command categories"><For each={categories}>{name => <button type="button" role="tab" class="commands-cat-pill" aria-selected={String(cat() === name)} onClick={() => setCat(name)}>{name}</button>}</For></div><div class="commands-list" aria-label="Available commands"><Show when={listMessage()}><p class="empty" data-tone={p.errors.commands && !p.data.commands ? 'error' : ''}>{listMessage()}</p></Show><For each={filtered()}>{(cmd,index) => <div class="command-entry"><button type="button" class="command-item" data-command={cmd.name} aria-expanded={mobile() ? String(selectedName() === cmd.name && expanded()) : undefined} aria-controls={mobile() ? `command-panel-${index()}` : undefined} aria-pressed={!mobile() ? String(selectedName() === cmd.name) : undefined} onClick={() => { if (mobile() && selectedName() === cmd.name && expanded()) setExpanded(false); else select(cmd); }}><div class="command-item-top"><span class="command-item-name">{cmd.name}</span><Show when={cmd.flag_letters}><span class="badge-flag">flag: {cmd.flag_letters}</span></Show></div><Show when={cmd.description}><span class="command-item-desc">{cmd.description}</span></Show><Show when={cmd.plugin}><div class="command-item-meta"><span class="badge-plugin">{cmd.plugin}</span></div></Show></button><Show when={mobile()}><div class="command-accordion-panel" id={`command-panel-${index()}`} hidden={selectedName() !== cmd.name || !expanded()}><Show when={selectedName() === cmd.name && expanded()}><Executor /></Show></div></Show></div>}</For></div></div><div id="commands-executor-home"><Show when={!mobile()}><Executor /></Show></div></div>
  </section>;
}
