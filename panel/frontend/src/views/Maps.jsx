import { createEffect, createMemo, createSignal, For, Show } from 'solid-js';
import { errorText } from '../panel';

const campaigns = { 1:'Dead Center', 2:'Dark Carnival', 3:'Swamp Fever', 4:'Hard Rain', 5:'The Parish', 6:'The Passing', 7:'The Sacrifice', 8:'No Mercy', 9:'Crash Course', 10:'Death Toll', 11:'Dead Air', 12:'Blood Harvest', 13:'Cold Stream', 14:'The Last Stand' };
const order = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
const number = new Intl.NumberFormat();
export function bytes(bytes) {
  if (bytes < 1024) return `${number.format(bytes)} B`;
  const units = ['KiB', 'MiB', 'GiB', 'TiB']; let value = bytes / 1024; let unit = 0;
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit++; }
  return `${number.format(Math.round(value * 10) / 10)} ${units[unit]}`;
}
export function jobTitle(job) {
  const fallback = `Workshop ${job.workshop_id}`;
  for (const candidate of [job.title, job.current?.id === job.workshop_id ? job.current.title : '', job.items?.length === 1 && job.items[0]?.id === job.workshop_id ? job.items[0].title : '']) {
    const title = typeof candidate === 'string' ? candidate.trim() : '';
    if (title && title !== fallback) return title;
  }
  return '';
}
export const jobLabel = job => jobTitle(job) || `Workshop ${job.workshop_id}`;
export function Progress(props) {
  const current = () => props.current;
  return <label class="workshop-progress-label">Downloading {current().title || `Workshop item ${current().id}`}<progress max={current().total_bytes > 0 ? current().total_bytes : 1} attr:value={current().total_bytes > 0 ? Math.min(current().downloaded_bytes, current().total_bytes) : undefined} /><span class="annotation">{current().total_bytes > 0 ? `${bytes(current().downloaded_bytes)} / ${bytes(current().total_bytes)} (${Math.min(100, Math.floor(current().downloaded_bytes / current().total_bytes * 100))}%)` : `${bytes(current().downloaded_bytes)} downloaded`}</span></label>;
}
function group(item) {
  if (item.category === 'builtin') {
    const campaign = /^c(\d+)m\d+_/i.exec(item.name); const title = campaign && campaigns[Number(campaign[1])];
    return title ? { key: `campaign:${campaign[1]}`, title, description: 'Built-in campaign' } : { key: 'builtin:other', title: 'Other built-in maps', description: 'Built-in' };
  }
  if (item.category === 'downloaded' && item.source) return { key: `vpk:${item.source}`, title: item.source, description: 'Downloaded VPK source' };
  return item.category === 'downloaded' ? { key: 'downloaded:unknown', title: 'Unknown source', description: 'Downloaded maps' } : { key: 'loose:other', title: 'Other loose maps', description: 'Unrecognized or manually installed maps' };
}
function title(g) {
  if (!g.key.startsWith('vpk:')) return g.title;
  const supplied = g.maps.find(item => typeof item.workshop_title === 'string' && item.workshop_title.trim());
  if (supplied) return supplied.workshop_title.trim();
  if (g.maps.length < 2) return g.title;
  const chapters = g.maps.map(item => /^(.+)_([0-9]+)$/.exec(item.name));
  if (chapters.some(chapter => !chapter)) return g.title;
  const base = chapters[0][1]; const numbers = new Set(chapters.map(chapter => Number(chapter[2])));
  return chapters.every(chapter => chapter[1].toLowerCase() === base.toLowerCase()) && numbers.size === chapters.length ? base : g.title;
}
function WorkshopJob(props) {
  const states = { queued:'Queued', running:'Running', complete:'Complete', partial:'Partial', failed:'Failed' };
  const statuses = { installed:['Installed','live'], skipped:['Skipped',''], failed:['Failed','error'] };
  const job = () => props.job;
  const meta = () => `${states[job().state] || job().state}${job().total ? ` / ${job().finished} of ${job().total} items processed` : ''}`;
  return <li class="workshop-job"><span class="annotation">{String(props.index() + 1).padStart(2, '0')}</span><details open><summary><strong>{jobLabel(job())}</strong><span class="annotation">{jobTitle(job()) ? `Workshop ${job().workshop_id} / ${meta()}` : meta()}</span></summary><Show when={job().error}><p class="workshop-error">{job().error}</p></Show><Show when={job().current} fallback={<Show when={job().state === 'running'}><p class="annotation">Reading Workshop item or collection…</p></Show>}>{current => <Progress current={current()} />}</Show><ul class="ledger workshop-results"><For each={job().items || []}>{(item, index) => <li><span class="annotation" aria-hidden="true">{String(index() + 1).padStart(2, '0')}</span><div class="identity"><strong>{item.title || `Workshop item ${item.id}`}</strong><small>{item.title ? `Workshop item ${item.id}${item.message ? ` / ${item.message}` : ''}` : (item.message || '')}</small></div><span class="annotation" data-tone={(statuses[item.status] || [item.status, ''])[1]}>{(statuses[item.status] || [item.status, ''])[0]}</span></li>}</For></ul></details></li>;
}
export default function Maps(props) {
  const p = props.panel;
  const [filter, setFilter] = createSignal(''); const [category, setCategory] = createSignal('all');
  const [url, setUrl] = createSignal(''); const [submitting, setSubmitting] = createSignal(false);
  const [workshopFeedback, setWorkshopFeedback] = createSignal(''); const [workshopTone, setWorkshopTone] = createSignal('');
  const [mapFeedback, setMapFeedback] = createSignal(''); const [mapTone, setMapTone] = createSignal('');
  const openGroups = new Map(); let searchedGroups = new Map();
  const jobs = () => p.data.workshop?.jobs || [];
  const queued = () => jobs().filter(job => job.state === 'queued').length;
  const active = () => jobs().filter(job => job.state === 'running').length;
  const applyDisabled = () => p.busy() || !!p.errors.mods || !['running', 'stopped', 'crashed'].includes(!p.errors.status && p.data.status?.state) || active() > 0 || queued() > 0;
  const current = () => p.errors.status ? '' : (p.data.status?.map || '').toLowerCase();
  const groups = createMemo(() => {
    const entries = new Map();
    for (const item of p.data.maps?.maps || []) { const g = group(item); if (!entries.has(g.key)) entries.set(g.key, { ...g, maps: [] }); entries.get(g.key).maps.push(item); }
    const term = filter().trim().toLowerCase();
    return [...entries.values()].map(g => { g.title = title(g); g.maps = g.maps.filter(item => (category() === 'all' || item.category === category()) && [item.name, item.source, g.title].some(value => (value || '').toLowerCase().includes(term))).sort((a,b) => order.compare(a.name,b.name)); return g; }).filter(g => g.maps.length).sort((a,b) => order.compare(a.title,b.title) || order.compare(a.key,b.key));
  });
  const count = () => groups().reduce((n, g) => n + g.maps.length, 0);
  const message = () => p.errors.maps ? `Map catalog unavailable: ${p.errors.maps}` : !p.data.maps?.maps ? 'Loading the map catalog…' : !p.data.maps.maps.length ? 'No maps found. Maps appear when the game or an enabled map add-on is installed.' : !count() ? 'No maps match your search and map type.' : '';
  const notify = (message, tone) => { setWorkshopFeedback(message); setWorkshopTone(tone); };
  async function submit(event) { event.preventDefault(); if (submitting()) return; setSubmitting(true); notify('Adding to the Workshop queue…','wait'); try { await p.api('workshop', { url: url().trim() }); setUrl(''); notify('Added to the Workshop queue.',''); } catch (error) { notify(errorText(error),'error'); } finally { setSubmitting(false); } }
  function apply() { const action = p.running() ? 'restart' : 'start'; p.action('server', {action}, notify, action === 'restart' ? 'Restarting the game…' : 'Starting the game…', action === 'restart' ? 'Game process restarted.' : 'Game process started.', ['status','mods','maps']); }
  createEffect(() => { if (props.active()) p.load('maps'); });
  return <section id="view-maps" aria-labelledby="title-maps" hidden={!props.active()}>
    <header class="view-heading"><div><h1 id="title-maps">Maps</h1><p>Change the running server to an installed map.</p></div><button type="button" disabled={p.loading.maps} onClick={() => p.load('maps')}>Refresh</button></header>
    <section class="workshop" aria-labelledby="workshop-heading"><div class="workshop-top"><div><h2 id="workshop-heading">Steam Workshop</h2><p>Queue a public Left 4 Dead 2 item or collection. New add-ons load on the next game start.</p></div><form onSubmit={submit}><label for="workshop-url">Steam Workshop URL</label><div class="workshop-controls"><input type="url" id="workshop-url" name="url" placeholder="https://steamcommunity.com/…" maxlength="2048" required value={url()} readOnly={submitting()} onInput={e => setUrl(e.currentTarget.value)} /><button type="submit" class="primary" disabled={submitting()}>Queue</button></div></form></div>
      <p class="feedback" role="status" data-tone={p.workshopConnection() === 'connected' ? '' : 'wait'}>{p.workshopConnection() === 'connected' ? '' : p.workshopConnection() === 'reconnecting' ? 'Disconnected; reconnecting automatically. ' : 'Connecting to Workshop queue. '}{active()} running / {queued()} queued / {jobs().length - active() - queued()} recent</p><p class="feedback" role="status" data-tone={workshopTone()}>{p.errors.workshop || workshopFeedback()}</p><ul class="ledger workshop-items" aria-label="Workshop queue and recent jobs"><For each={jobs()}>{(job, index) => <WorkshopJob job={job} index={index} />}</For></ul>
      <Show when={p.data.mods?.pending_restart && jobs().some(job => job.items.some(item => item.status === 'installed'))}><div class="apply-strip"><div><strong>Workshop add-ons installed</strong><p>Once the queue drains, start or restart to load them and refresh the map catalog.</p></div><button type="button" class="primary" disabled={applyDisabled()} onClick={apply}>{p.running() ? 'Apply & restart' : 'Apply & start'}</button></div></Show></section>
    <div class="ledger-toolbar"><div class="ledger-field ledger-search"><label for="map-filter">Find a map</label><input type="search" id="map-filter" placeholder="Name, campaign or source" autocomplete="off" value={filter()} onInput={e => { setFilter(e.currentTarget.value); searchedGroups = new Map(); }} /></div><div class="ledger-field"><label for="map-category">Map type</label><select id="map-category" value={category()} onChange={e => setCategory(e.currentTarget.value)}><option value="all">All maps</option><option value="builtin">Built-in</option><option value="downloaded">Downloaded</option><option value="other">Other loose maps</option></select></div><span class="annotation">{p.data.maps?.maps ? `${count()} of ${p.data.maps.maps.length} maps` : ''}</span></div>
    <p class="feedback" role="status" data-tone={mapTone()}>{mapFeedback()}</p><Show when={message()}><p class="empty" role="status" data-tone={p.errors.maps ? 'error' : ''}>{message()}</p></Show>
    <ul class="ledger" aria-label="Map catalog"><For each={groups()}>{g => <li class="map-group"><details open={filter().trim() ? searchedGroups.get(g.key) ?? true : openGroups.get(g.key) ?? false} onToggle={e => (filter().trim() ? searchedGroups : openGroups).set(g.key, e.currentTarget.open)}><summary><span class="map-group-identity"><strong>{g.title}</strong><small>{g.description}</small></span><span class="annotation">{g.maps.length} {g.maps.length === 1 ? 'map' : 'maps'}{g.maps.some(item => item.name.toLowerCase() === current()) ? ' / Current map' : ''}</span></summary><ul class="ledger map-group-list"><For each={g.maps}>{(item, index) => <li classList={{ 'map-active': item.name.toLowerCase() === current() }}><span class="annotation" aria-hidden="true">{String(index() + 1).padStart(2, '0')}</span><div class="identity"><strong>{item.name}</strong><small>{({builtin:'Built-in', downloaded:'Downloaded', other:'Other loose map'})[item.category] || 'Other loose map'} / {item.source}{item.name.toLowerCase() === current() ? ' / Current map' : ''}</small></div><button type="button" data-name={item.name} disabled={p.busy() || !!p.errors.maps || !p.running() || item.name.toLowerCase() === current()} aria-label={`${item.name.toLowerCase() === current() ? 'Current map' : 'Change map'} ${item.name}`} onClick={() => p.action('maps', {name:item.name}, (message,tone) => { setMapFeedback(message); setMapTone(tone); }, `Sending changelevel for ${item.name}…`, `Map change requested: ${item.name}.`, ['status'])}>{item.name.toLowerCase() === current() ? 'Current map' : 'Change map'}</button></li>}</For></ul></details></li>}</For></ul>
  </section>;
}
