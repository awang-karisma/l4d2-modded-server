import { createEffect, For, Show } from 'solid-js';

const number = new Intl.NumberFormat();
export default function Rankings(props) {
  const p = props.panel;
  const result = () => p.data.rankings;
  const message = () => p.errors.rankings ? `Rankings unavailable: ${p.errors.rankings}` : !result() ? 'Loading rankings…' : !result().players.length ? 'No players ranked yet. Players appear after the stats plugin sends an event.' : '';
  createEffect(() => { if (props.active()) p.load('rankings'); });
  return <section id="view-rankings" aria-labelledby="title-rankings" hidden={!props.active()}>
    <header class="view-heading"><div><h1 id="title-rankings">Rankings</h1><p>Lifetime points from SourceMod events. Up to 100 players.</p></div><button type="button" disabled={p.loading.rankings} onClick={() => p.load('rankings')}>Refresh</button></header>
    <Show when={result()?.dropped_events}><p id="dropped" class="notice">{number.format(result().dropped_events)} stats {result().dropped_events === 1 ? 'event' : 'events'} could not be recorded since the dashboard started.</p></Show>
    <Show when={message()}><p class="empty" role="status" data-tone={p.errors.rankings ? 'error' : ''}>{message()}</p></Show>
    <Show when={result()?.players.length}><p class="rank-hint">Scroll the table to see all columns.</p><div id="rankings-table" class="rank-scroll" tabindex="0" role="region" aria-label="Player rankings table"><table><caption class="visually-hidden">Player rankings by points, highest first</caption><thead><tr><th scope="col">Rank</th><th scope="col">Player</th><th scope="col">Points</th><th scope="col">Common</th><th scope="col">Special</th><th scope="col">Headshots</th><th scope="col">Revives</th><th scope="col">Finales</th></tr></thead><tbody><For each={result().players}>{player => <tr><th scope="row">{String(player.rank).padStart(2, '0')}</th><td>{player.name || 'Unnamed player'}<small>{player.steam_id}</small></td><For each={['points', 'common_kills', 'special_kills', 'headshots', 'revives', 'campaigns']}>{field => <td>{number.format(player[field])}</td>}</For></tr>}</For></tbody></table></div></Show>
    <p class="score-key"><strong>Scoring</strong> Common 1 <span>·</span> Special 5 <span>·</span> Headshot +1 <span>·</span> Revive 5 <span>·</span> Finale 25</p>
  </section>;
}
