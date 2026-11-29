import { createEffect, createSignal, For, Show } from 'solid-js';

export default function Mods(props) {
  const p = props.panel;
  const [feedback, setFeedback] = createSignal('');
  const [tone, setTone] = createSignal('');
  const notify = (text, nextTone) => { setFeedback(text); setTone(nextTone); };
  const mods = () => p.data.mods?.mods;
  const message = () => p.errors.mods ? `Mod inventory unavailable: ${p.errors.mods}` : !mods() ? 'Reading installed mods…' : !mods().length ? 'No mods found. Drop VPK add-ons or SMX plugins into the mods volume, then refresh.' : '';
  const applyDisabled = () => p.busy() || !!p.errors.mods || !['running', 'stopped', 'crashed'].includes(!p.errors.status && p.data.status?.state) || (p.data.workshop?.jobs || []).some(job => ['queued', 'running'].includes(job.state));
  const restart = () => p.action('server', { action: 'restart' }, notify, 'Restarting the game…', 'Game process restarted.', ['status', 'mods']);
  createEffect(() => { if (props.active()) p.load('mods'); });
  return <section id="view-mods" aria-labelledby="title-mods" hidden={!props.active()}>
    <header class="view-heading"><div><h1 id="title-mods">Mods</h1><p>Manage add-ons and SourceMod plugins dropped into the mods volume.</p></div><button type="button" disabled={p.loading.mods} onClick={() => p.load('mods')}>Refresh</button></header>
    <Show when={p.data.mods?.pending_restart}><div class="apply-strip"><div><strong>Restart required</strong><p>Changes are saved on disk. Start or restart the game to load them.</p></div><button type="button" class="primary" disabled={applyDisabled()} onClick={restart}>Apply &amp; restart</button></div></Show>
    <p class="feedback" role="status" data-tone={tone()}>{feedback()}</p><Show when={message()}><p class="empty" role="status" data-tone={p.errors.mods ? 'error' : ''}>{message()}</p></Show>
    <ul class="ledger" aria-label="Installed mods"><For each={mods() || []}>{(item, index) => <li><span class="annotation" aria-hidden="true">{String(index() + 1).padStart(2, '0')}</span><div class="identity"><strong>{item.name}</strong><small>{item.kind === 'vpk' ? 'VPK add-on' : 'SourceMod plugin'} / {item.enabled ? 'Enabled' : 'Disabled'}</small></div><Show when={item.managed} fallback={<span class="annotation">Installed only</span>}><button type="button" data-name={item.name} data-kind={item.kind} disabled={p.busy() || !!p.errors.mods} aria-label={`${item.enabled ? 'Disable' : 'Enable'} ${item.name}`} onClick={() => p.action('mods', { kind: item.kind, name: item.name, enabled: !item.enabled }, notify, `Saving ${item.name}…`, `${item.name}: change saved.`, ['mods'])}>{item.enabled ? 'Disable' : 'Enable'}</button></Show></li>}</For></ul>
  </section>;
}
