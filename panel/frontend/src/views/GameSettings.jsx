import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js';
import { errorText } from '../panel';

const launchFields = [
  ['start_map', 'Starting map'], ['gamemode', 'Game mode'], ['maxplayers', 'Player limit'],
  ['tickrate', 'Tick rate'], ['sv_lan', 'LAN mode'], ['extra_args', 'Extra arguments'],
];
const runtimeFields = [
  ['hostname', 'Server name'], ['sv_region', 'Region'], ['z_difficulty', 'Difficulty'],
  ['sv_steamgroup', 'Steam group'], ['sv_steamgroup_exclusive', 'Steam group exclusive'],
  ['sv_gametypes', 'Game types'], ['sv_password', 'Server password'],
  ['sv_consistency', 'Consistency'], ['sv_allow_lobby_connect_only', 'Lobby connections only'],
  ['sv_cheats', 'Cheats'], ['sv_alltalk', 'All-talk'], ['sv_voiceenable', 'Voice'],
  ['sv_logbans', 'Log bans'], ['sv_logecho', 'Log echo'], ['sv_logfile', 'Log file'], ['sv_log_onefile', 'Single log file'],
];
const launchKeys = new Set(launchFields.map(([key]) => key));

export default function GameSettings(props) {
  const [saved, setSaved] = createSignal(null);
  const [preview, setPreview] = createSignal(null);
  const [draft, setDraft] = createSignal({});
  const [pending, setPending] = createSignal(false);
  const [previewCurrent, setPreviewCurrent] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [message, setMessage] = createSignal('');
  const [error, setError] = createSignal('');
  const hasSaved = createMemo(() => !!saved());
  const [confirmOverride, setConfirmOverride] = createSignal(false);
  const [step, setStep] = createSignal(0);
  let previewVersion = 0, timer, pollTimer, loading = false, disposed = false, heading;
  const current = () => preview() || saved();
  const dirty = () => Object.keys(draft()).length > 0;
  const confirmationNeeded = () => !!current()?.launch?.overrides?.length && (props.setup || Object.keys(draft()).some(key => launchKeys.has(key)));
  const valid = () => !!current() && previewCurrent() && !pending() && !error() && Object.keys(current().issues || {}).length === 0 && current().launch?.next_argv !== null;
  const readyToSave = () => valid() && (!confirmationNeeded() || confirmOverride()) && !busy();
  async function load() {
    if (loading || disposed) return;
    loading = true;
    try {
      const result = await props.api('config');
      if (!disposed) {
        setSaved(result);
        if (!dirty()) { setPreview(result); setError(''); }
        else {
          const version = previewVersion;
          const refreshed = await props.api('config/preview', { values: draft() });
          if (!disposed && version === previewVersion) { setPreview(refreshed); setError(''); }
        }
      }
    } catch (e) { if (!disposed) setError(errorText(e)); }
    finally { loading = false; }
  }
  createEffect(() => {
    if (!props.active()) return;
    load();
    if (!props.setup) pollTimer = setInterval(load, 2000);
    onCleanup(() => { clearInterval(pollTimer); });
  });
  createEffect(() => {
    const patch = draft();
    if (!hasSaved()) return;
    const version = ++previewVersion;
    clearTimeout(timer);
    setPending(true); setPreviewCurrent(false); setConfirmOverride(false);
    timer = setTimeout(async () => {
      try {
        const result = await props.api('config/preview', { values: patch });
        if (!disposed && version === previewVersion) { setPreview(result); setPreviewCurrent(true); setError(''); }
      } catch (e) { if (!disposed && version === previewVersion) setError(errorText(e)); }
      finally { if (!disposed && version === previewVersion) setPending(false); }
    }, 250);
  });
  onCleanup(() => { disposed = true; clearTimeout(timer); clearInterval(pollTimer); previewVersion++; });
  function change(key, value, force = false) {
    setDraft(previous => {
      const next = { ...previous };
      if (!force && value === saved()?.values?.[key]) delete next[key]; else next[key] = value;
      return next;
    });
    setMessage('');
  }
  function fieldValue(key) {
    return typeof draft()[key] === 'string' ? draft()[key] : (current()?.values?.[key] ?? '');
  }
  async function save(start = false) {
    if (!readyToSave()) return;
    setBusy(true); setError(''); setMessage('Saving…');
    try {
      if (props.setup) {
        const result = await props.api('setup', { values: draft(), start, confirm_managed_overrides: confirmOverride() });
        props.onComplete(result);
      } else {
        const result = await props.api('config', { values: draft(), confirm_managed_overrides: confirmOverride() });
        setSaved(result); setPreview(result); setDraft({}); setMessage('Saved. Runtime changes are applied when the bridge is ready.');
      }
    } catch (e) {
      if (props.setup && e?.status === 409 && e.message === 'game setup already complete') { props.onConcurrentComplete(); return; }
      setError(errorText(e)); setMessage('');
    } finally { setBusy(false); }
  }
  async function bridgeAction(action) {
    if (busy()) return;
    if (action === 'pull' && dirty() && !window.confirm('Pulling live values will discard your unsaved edits. Continue?')) return;
    setBusy(true); setError('');
    try { const result = await props.api(`config/${action}`, {}); setSaved(result); setPreview(result); if (action === 'pull') setDraft({}); setMessage(action === 'pull' ? 'Live values pulled.' : 'Saved values pushed.'); }
    catch (e) { setError(errorText(e)); }
    finally { setBusy(false); }
  }
  function navigate(next) { setStep(next); queueMicrotask(() => heading?.focus()); }
  function Fields(fieldProps) {
    return <div class="game-settings-fields"><For each={fieldProps.fields}>{([key, label]) => <div class="game-setting">
      <div class="game-setting-title"><label for={`game-${props.setup ? 'setup-' : ''}${key}`}>{label} <code>{key}</code></label><span class="annotation">{current()?.sources?.[key] || 'default'}</span></div>
      <Show when={key !== 'extra_args'} fallback={<textarea id={`game-${props.setup ? 'setup-' : ''}${key}`} rows="3" spellcheck="false" value={fieldValue(key)} onInput={e => change(key, e.currentTarget.value)} />}>
        <input id={`game-${props.setup ? 'setup-' : ''}${key}`} type={key === 'sv_password' ? 'password' : 'text'} autocomplete="off" spellcheck="false" value={fieldValue(key)} onInput={e => change(key, e.currentTarget.value)} />
      </Show>
      <Show when={current()?.issues?.[key]}><small role="alert" data-tone="error">{current().issues[key]}</small></Show>
      <Show when={key === 'extra_args'}><small>Shell-style quoting is supported; commands and substitutions are not executed. Do not put secrets in arguments: the operating system can expose them.</small></Show>
      <Show when={!props.setup && !launchKeys.has(key)}><small>{key === 'sv_password' ? (current()?.password_applied ? 'Applied' : 'Not confirmed') : `Live: ${Object.hasOwn(current()?.live || {}, key) ? current().live[key] : 'Not reported'}`}</small></Show>
      <div class="actions"><Show when={!props.setup && saved()?.sources?.[key] === 'database'}><button type="button" onClick={() => change(key, null, true)}>Reset to environment/default</button></Show><Show when={key === 'sv_password'}><button type="button" onClick={() => change(key, '', true)}>Clear password</button></Show></div>
    </div>}</For></div>;
  }
  function Arguments() {
    const launch = () => current()?.launch;
    return <div class="game-arguments"><h3>Next-start arguments</h3><Show when={launch()?.next_argv} fallback={<p>Arguments unavailable until launch settings are valid.</p>}>
      <p class="annotation">Binary: <code>{launch().binary}</code></p><div class="game-argv"><For each={launch().next_argv}>{arg => <code>{JSON.stringify(arg)}</code>}</For></div>
    </Show>
    <Show when={launch()?.restart_required}><p role="status">Restart required: the running process uses different arguments.</p><h4>Running arguments</h4><div class="game-argv"><For each={launch().running_argv || []}>{arg => <code>{JSON.stringify(arg)}</code>}</For></div></Show>
    <Show when={launch()?.overrides?.length}><p class="notice">Extra arguments override managed launch options. The panel's configured values are unchanged.</p><Show when={launch().overrides.some(item => ['-ip','-port','+clientport'].includes(item.flag))}><p class="notice">Address or port overrides can disagree with published ports and the panel's management target.</p></Show><ul><For each={launch().overrides}>{item => <li><code>{item.flag}</code>: {item.generated.map(JSON.stringify).join(' ') || '(no value)'} → {item.effective.map(JSON.stringify).join(' ') || '(no value)'}</li>}</For></ul></Show>
    </div>;
  }
  return <section class="game-settings" aria-labelledby="game-settings-title">
    <Show when={props.setup}><p class="annotation">Step {step() + 1} of 3</p></Show>
    <h2 id="game-settings-title" tabindex="-1" ref={heading}>{props.setup ? ['Launch settings', 'Runtime settings', 'Review and finish'][step()] : 'Game configuration'}</h2>
    <p>Values resolve from saved overrides, the environment, then built-in defaults.</p>
    <Show when={error()}><p role="alert" data-tone="error">{error()} <button type="button" onClick={() => { load(); setDraft({ ...draft() }); }}>Retry</button></p></Show>
    <Show when={!saved()}><p role="status">Loading game settings…</p></Show>
    <Show when={saved()}>
      <Show when={!props.setup || step() === 0}><Arguments /><Fields fields={launchFields} /></Show>
      <Show when={!props.setup || step() === 1}><Show when={!props.setup}><h3>Runtime settings</h3></Show><Fields fields={runtimeFields} /></Show>
      <Show when={props.setup && step() === 2}><Arguments /><h3>Effective settings</h3><dl class="game-review"><For each={[...launchFields, ...runtimeFields]}>{([key, label]) => <><dt>{label} <span class="annotation">{current()?.sources?.[key]}</span></dt><dd>{key === 'sv_password' ? '••••••••' : key === 'extra_args' ? 'See redacted arguments above' : (current()?.values?.[key] || '(empty)')}</dd></>}</For></dl></Show>
      <Show when={confirmationNeeded()}><label class="game-confirm"><input type="checkbox" checked={confirmOverride()} onChange={e => setConfirmOverride(e.currentTarget.checked)} /> I understand these managed argument overrides.</label></Show>
      <p role="status">{pending() ? 'Updating preview…' : message()}</p>
      <Show when={!props.setup}><p role="status">Bridge: {current()?.bridge || 'offline'}{current()?.error ? ` — ${current().error}` : ''}</p></Show>
      <div class="actions game-settings-actions">
        <Show when={props.setup && step() > 0}><button type="button" onClick={() => navigate(step() - 1)}>Back</button></Show>
        <Show when={props.setup && step() < 2}><button type="button" onClick={() => navigate(step() + 1)}>Next</button></Show>
        <Show when={props.setup && step() === 2}><button type="button" disabled={!readyToSave()} onClick={() => save(false)}>Save without starting</button><button type="button" disabled={!readyToSave()} onClick={() => save(true)}>Save and start</button></Show>
        <Show when={!props.setup}><button type="button" disabled={busy() || !['ready','error'].includes(current()?.bridge)} onClick={() => bridgeAction('push')}>Push saved</button><button type="button" disabled={busy() || !['ready','error'].includes(current()?.bridge)} onClick={() => bridgeAction('pull')}>Pull live</button><button type="button" disabled={!dirty() || !readyToSave()} onClick={() => save(false)}>Save changes</button></Show>
      </div>
    </Show>
  </section>;
}
