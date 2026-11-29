import { batch, createEffect, createMemo, createSignal, For, onMount, Show } from 'solid-js';

const number = new Intl.NumberFormat();
export default function Rankings(props) {
  const p = props.panel;
  const [campaigns, setCampaigns] = createSignal([]);
  const [campaignId, setCampaignId] = createSignal('');
  const [mapName, setMapName] = createSignal('');
  const visibleCampaigns = createMemo(() => {
    const id = campaignId();
    return id ? campaigns().filter(c => String(c.id) === id) : campaigns();
  });
  const rankingsParams = () => {
    const map = mapName();
    if (map) return { map };
    const campaign = campaignId();
    if (campaign) return { campaign };
    return undefined;
  };
  const hasFilter = () => Boolean(campaignId() || mapName());
  async function loadCampaigns() {
    try {
      const res = await p.api('campaigns');
      setCampaigns(Array.isArray(res?.campaigns) ? res.campaigns : []);
    } catch {
      // Keep existing campaigns state; rankings still load.
    }
  }
  function onCampaignChange(value) {
    batch(() => {
      setCampaignId(value);
      setMapName('');
    });
  }
  function resetFilters() {
    batch(() => {
      setCampaignId('');
      setMapName('');
    });
  }
  const result = () => p.data.rankings;
  const message = () => p.errors.rankings
    ? `Rankings unavailable: ${p.errors.rankings}`
    : !result()
      ? 'Loading rankings…'
      : !result().players.length
        ? hasFilter()
          ? 'No players ranked for the selected filter yet.'
          : 'No players ranked yet. Players appear after the stats plugin sends an event.'
        : '';
  onMount(loadCampaigns);
  createEffect(() => { if (props.active()) p.load('rankings', rankingsParams()); });
  return <section id="view-rankings" aria-labelledby="title-rankings" hidden={!props.active()}>
    <header class="view-heading"><div><h1 id="title-rankings">Rankings</h1><p>Lifetime points from SourceMod events. Up to 100 players.</p></div><button type="button" disabled={p.loading.rankings} onClick={() => { if (!campaigns().length) loadCampaigns(); p.load('rankings', rankingsParams()); }}>Refresh</button></header>
    <div class="ledger-toolbar rankings-toolbar">
      <div class="ledger-field">
        <label for="rankings-campaign">Campaign</label>
        <select id="rankings-campaign" value={campaignId()} onChange={e => onCampaignChange(e.currentTarget.value)}>
          <option value="">All Campaigns</option>
          <For each={campaigns()}>{c => <option value={String(c.id)}>{c.name}</option>}</For>
        </select>
      </div>
      <div class="ledger-field">
        <label for="rankings-map">Map</label>
        <select id="rankings-map" value={mapName()} onChange={e => setMapName(e.currentTarget.value)}>
          <option value="">All Maps</option>
          <For each={visibleCampaigns()}>{c => <optgroup label={c.name}><For each={c.maps || []}>{m => <option value={m.map_name}>{m.map_name}</option>}</For></optgroup>}</For>
        </select>
      </div>
      <button type="button" disabled={!hasFilter()} onClick={resetFilters}>Reset</button>
    </div>
    <Show when={result()?.dropped_events}><p id="dropped" class="notice">{number.format(result().dropped_events)} stats {result().dropped_events === 1 ? 'event' : 'events'} could not be recorded since the dashboard started.</p></Show>
    <Show when={message()}><p class="empty" role="status" data-tone={p.errors.rankings ? 'error' : ''}>{message()}</p></Show>
    <Show when={result()?.players.length}><p class="rank-hint">Scroll the table to see all columns.</p><div id="rankings-table" class="rank-scroll" tabindex="0" role="region" aria-label="Player rankings table"><table><caption class="visually-hidden">Player rankings by points, highest first</caption><thead><tr><th scope="col">Rank</th><th scope="col">Player</th><th scope="col">Points</th><th scope="col">Common</th><th scope="col">Special</th><th scope="col">Headshots</th><th scope="col">Revives</th><th scope="col">Finales</th></tr></thead><tbody><For each={result().players}>{player => <tr><th scope="row">{String(player.rank).padStart(2, '0')}</th><td>{player.name || 'Unnamed player'}<small>{player.steam_id}</small></td><For each={['points', 'common_kills', 'special_kills', 'headshots', 'revives', 'campaigns']}>{field => <td>{number.format(player[field])}</td>}</For></tr>}</For></tbody></table></div></Show>
    <p class="score-key"><strong>Scoring</strong> Common 1 <span>·</span> Special 5 <span>·</span> Headshot +1 <span>·</span> Revive 5 <span>·</span> Finale 25</p>
  </section>;
}
