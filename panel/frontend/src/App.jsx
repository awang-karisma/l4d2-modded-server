import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import { api, createPanel } from './panel';
import Server from './views/Server';
import Console from './views/Console';
import Commands from './views/Commands';
import Maps, { bytes, jobLabel } from './views/Maps';
import Mods from './views/Mods';
import Rankings from './views/Rankings';
import Config from './views/Config';
import Files from './views/Files';
import Setup from './views/Setup';

const views = ['server','console','commands','maps','mods','rankings','config','files'];
function DownloadStatus(props) {
  const p = props.panel; const [open, setOpen] = createSignal(false); let toggle; let container;
  const jobs = () => p.data.workshop?.jobs || [];
  const running = () => jobs().find(job => job.state === 'running');
  const queued = () => jobs().filter(job => job.state === 'queued');
  const current = () => p.workshopConnection() === 'connected' && running()?.current;
  const status = createMemo(() => {
    if (p.workshopConnection() === 'connecting') return ['Connecting to Workshop…','Connecting to Workshop queue…',''];
    if (p.workshopConnection() === 'reconnecting') return ['Disconnected; reconnecting…','Disconnected from Workshop queue; reconnecting automatically.','error'];
    if (running()) { const label = jobLabel(running()); return [`Downloading ${label}${queued().length ? ` (+${queued().length} queued)` : ''}`,`Downloading ${label}${queued().length ? ` · ${queued().length} queued` : ''}`,'wait']; }
    if (queued().length === 1) { const text = `Queued ${jobLabel(queued()[0])}`; return [text,text,'wait']; }
    if (queued().length > 1) { const label = jobLabel(queued()[queued().length - 1]); return [`${queued().length} queued · next: ${label}`,`${queued().length} downloads queued (next: ${label})`,'wait']; }
    const latest = jobs()[0];
    if (latest?.state === 'failed' || latest?.state === 'partial') { const label = jobLabel(latest); return [latest.state === 'failed' ? `Failed: ${label}` : `Finished with errors: ${label}`,latest.state === 'failed' ? `Latest download failed: ${label}.` : `Latest download finished with errors: ${label}.`,'error']; }
    if (latest?.state === 'complete') { const label = jobLabel(latest); return [`Complete: ${label}`,`Latest download complete: ${label}.`,'live']; }
    return ['No downloads queued.','No downloads queued.',''];
  });
  const inlineAmount = () => { const c = current(); if (!c) return ''; if (c.total_bytes <= 0) return bytes(c.downloaded_bytes); const down = bytes(c.downloaded_bytes).split(' '); const total = bytes(c.total_bytes).split(' '); return `${Math.min(100,Math.floor(c.downloaded_bytes / c.total_bytes * 100))}% · ${down.length === 2 && total.length === 2 && down[1] === total[1] ? `${down[0]} / ${total.join(' ')}` : `${down.join(' ')} / ${total.join(' ')}`}`; };
  createEffect(() => { props.view(); setOpen(false); });
  onMount(() => { const click = event => { if (open() && !container.contains(event.target)) setOpen(false); }; const key = event => { if (event.key === 'Escape' && open()) { event.preventDefault(); setOpen(false); toggle.focus(); } }; document.addEventListener('click',click); document.addEventListener('keydown',key); onCleanup(() => { document.removeEventListener('click',click); document.removeEventListener('keydown',key); }); });
  return <aside ref={container} class="download-status" aria-label="Workshop downloads" data-tone={status()[2]} data-downloading={String(!!current())}><div class="download-status-row"><span class="download-status-dot" aria-hidden="true" /><span class="download-status-label">Workshop</span><span id="download-status-text" role="status" title={status()[1]}>{status()[0]}</span><Show when={current()}><span id="download-inline-amount" class="annotation">{inlineAmount()}</span></Show><a class="download-maps-link" href="#maps" onClick={() => setOpen(false)}>Maps</a><button ref={toggle} type="button" class="download-details-toggle" aria-expanded={String(open())} aria-controls="download-details" aria-label="Workshop download details" onClick={() => setOpen(!open())}><svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true"><path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" stroke-width="1.6" stroke-linecap="square" /></svg></button></div>
    <Show when={current()}>{c => <div class="download-inline-progress" aria-hidden="true"><progress max={c().total_bytes > 0 ? c().total_bytes : 1} attr:value={c().total_bytes > 0 ? Math.min(c().downloaded_bytes,c().total_bytes) : undefined} /></div>}</Show>
    <div id="download-details" class="download-details" hidden={!open()}><div class="download-details-head"><strong>Workshop downloads</strong><a href="#maps" onClick={() => setOpen(false)}>Open Maps &amp; queue</a></div><p>{status()[1]}</p><Show when={current()}>{c => <div id="download-progress"><label for="download-progress-bar">Downloading {c().title || `Workshop item ${c().id}`}</label><progress id="download-progress-bar" max={c().total_bytes > 0 ? c().total_bytes : 1} attr:value={c().total_bytes > 0 ? Math.min(c().downloaded_bytes,c().total_bytes) : undefined} /><span id="download-progress-amount" class="annotation">{c().total_bytes > 0 ? `${bytes(c().downloaded_bytes)} / ${bytes(c().total_bytes)} (${Math.min(100,Math.floor(c().downloaded_bytes / c().total_bytes * 100))}%)` : `${bytes(c().downloaded_bytes)} downloaded`}</span></div>}</Show></div></aside>;
}
const loginMessages = {
  invalid: 'Sign-in expired or could not be verified. Try again.',
  cancelled: 'Sign-in was cancelled.',
  denied: 'This account is not allowed to manage the server.',
  unavailable: 'Sign-in is temporarily unavailable. Try again.',
};

function Dashboard(props) {
  const initial = () => views.includes(location.hash.slice(1)) ? location.hash.slice(1) : 'server';
  const [view, setView] = createSignal(initial());
  const p = createPanel(view, { onUnauthorized: props.onUnauthorized, recheckAuth: props.recheckAuth });
  const status = () => p.errors.status ? null : p.data.status;
  const signal = () => {
    if (p.errors.status) return ['Disconnected','error'];
    if (!status()) return ['Connecting','neutral'];
    return ({running:status().query_reachable ? ['Online','live'] : [status().uptime_seconds < 12 ? 'Starting' : 'Query offline','wait'], restarting:['Restarting','wait'], stopping:['Stopping','wait'], stopped:['Stopped','neutral'], crashed:['Game exited','error']})[status().state] || ['Connecting','neutral'];
  };
  onMount(() => { const hashchange = () => { if (location.hash !== '#workspace') setView(initial()); }; window.addEventListener('hashchange',hashchange); onCleanup(() => window.removeEventListener('hashchange',hashchange)); });
  createEffect(() => { const value = view(); document.title = `${value[0].toUpperCase()}${value.slice(1)} / Field Ledger`; });
  return <><a class="skip-link" href="#workspace">Skip to workspace</a><div class="frame"><header class="masthead"><a class="brand" href="#server"><img src="/mark.svg" alt="" width="40" height="40" /><span><strong>Field Ledger</strong><small>Left 4 Dead 2 server</small></span></a><DownloadStatus panel={p} view={view} /><div class="masthead-status"><div class="signal" data-tone={signal()[1]}><span aria-hidden="true" /><span>{signal()[0]}</span></div><Show when={props.mode === 'oidc'}><form class="logout-form" method="post" action="/auth/logout"><button type="submit">Sign out</button></form></Show></div></header><Show when={props.basicNotice}><p class="connection notice" role="alert">Session credentials are no longer accepted. Reload the dashboard to sign in as admin.</p></Show><div class="layout"><nav class="index" aria-label="Server tools"><For each={views}>{(name,index) => <a href={`#${name}`} data-view={name} aria-current={view() === name ? 'page' : undefined}><span>{String(index()+1).padStart(2,'0')}</span> {name[0].toUpperCase() + name.slice(1)}</a>}</For></nav><main id="workspace" tabindex="-1"><Show when={p.errors.status}><p class="connection notice">Status unavailable: {p.errors.status} Retrying automatically.</p></Show><Server panel={p} active={() => view() === 'server'} /><Console panel={p} active={() => view() === 'console'} /><Commands panel={p} active={() => view() === 'commands'} /><Maps panel={p} active={() => view() === 'maps'} /><Mods panel={p} active={() => view() === 'mods'} /><Rankings panel={p} active={() => view() === 'rankings'} /><Config panel={p} active={() => view() === 'config'} /><Files panel={p} active={() => view() === 'files'} /></main></div><footer class="footer"><span>Field Ledger</span><span>SRCDS / SourceMod</span></footer></div></>;
}

export default function App() {
  const [auth, setAuth] = createSignal(null);
  const [probeError, setProbeError] = createSignal(null);
  const [basicNotice, setBasicNotice] = createSignal(false);
  const [setup, setSetup] = createSignal(null);
  const [setupError, setSetupError] = createSignal('');
  const [startNotice, setStartNotice] = createSignal('');
  let setupVersion = 0;

  async function loadSetup() {
    const version = ++setupVersion;
    setSetup(null); setSetupError('');
    try { const result = await api('setup'); if (version === setupVersion) setSetup(result); }
    catch (error) { if (version === setupVersion) { if (error?.status === 401) handleUnauthorized(); setSetupError(error.message || 'Could not check game setup.'); } }
  }
  async function setupAPI(...args) {
    try { return await api(...args); } catch (error) { if (error?.status === 401) handleUnauthorized(); throw error; }
  }
  let inflightProbe = null;

  const loginNotice = () => {
    const key = new URLSearchParams(location.search).get('login');
    return key && Object.hasOwn(loginMessages, key) ? loginMessages[key] : '';
  };

  function runProbe(mounted) {
    if (inflightProbe) return inflightProbe;
    if (!mounted) setProbeError(null);
    const promise = api('auth').then(result => {
      setProbeError(null);
      if (result?.mode === 'oidc' || result?.mode === 'basic') {
        setAuth(result);
        if (result.authenticated) setBasicNotice(false);
      } else if (!mounted) {
        setProbeError({ status: 0 });
      }
    }).catch(error => {
      if (mounted) {
        if (error?.status === 401 && auth()?.mode === 'basic') setBasicNotice(true);
        return;
      }
      setProbeError({ status: error?.status || 0 });
    }).finally(() => {
      if (inflightProbe === promise) inflightProbe = null;
    });
    inflightProbe = promise;
    return promise;
  }

  function handleUnauthorized() {
    const current = auth();
    if (current?.mode === 'oidc') {
      setAuth({ mode: 'oidc', authenticated: false });
      return;
    }
    if (current?.mode === 'basic') {
      setBasicNotice(true);
    }
  }

  function recheckAuth() {
    const current = auth();
    if (current?.mode !== 'oidc') return Promise.resolve();
    return runProbe(true);
  }

  onMount(() => {
    runProbe(false);
    const onPageShow = event => {
      if (event.persisted) {
        setAuth(null);
        setBasicNotice(false);
        runProbe(false);
      }
    };
    window.addEventListener('pageshow', onPageShow);
    onCleanup(() => window.removeEventListener('pageshow', onPageShow));
  });

  createEffect(() => {
    if (auth()?.authenticated) loadSetup();
    else { setupVersion++; setSetup(null); }
  });

  createEffect(() => {
    const current = auth();
    if (!current) {
      document.title = probeError() ? 'Access check failed / Field Ledger' : 'Checking access / Field Ledger';
    } else if (!current.authenticated) {
      document.title = 'Sign in / Field Ledger';
    }
  });

  return <Show when={auth()?.authenticated} fallback={
    <div class="frame">
      <header class="masthead">
        <span class="brand"><img src="/mark.svg" alt="" width="40" height="40" /><span><strong>Field Ledger</strong><small>Left 4 Dead 2 server</small></span></span>
      </header>
      <main class="auth-gate">
        <Show when={auth() && !auth().authenticated} fallback={
          <Show when={probeError()} fallback={<p role="status">Checking access...</p>}>
            {err => <>
              <h1>Panel access unavailable</h1>
              <p role="alert">Could not check panel access.</p>
              <Show when={err().status === 401}><p>Reload the panel to get the browser Basic Auth sign-in prompt.</p></Show>
              <div class="auth-actions"><button type="button" onClick={() => runProbe(false)}>Retry</button></div>
            </>}
          </Show>
        }>
          <h1>Sign in to Field Ledger</h1>
          <p>Use an approved account from your configured identity provider.</p>
          <Show when={loginNotice()}><p class="notice" role="alert">{loginNotice()}</p></Show>
          <div class="auth-actions"><a class="auth-button" href="/auth/login">Continue to sign in</a></div>
        </Show>
      </main>
    </div>
  }>
    <Show when={setup()} fallback={<div class="frame"><main class="auth-gate"><Show when={setupError()} fallback={<p role="status">Checking game setup…</p>}><p role="alert">{setupError()}</p><button type="button" onClick={loadSetup}>Retry</button></Show></main></div>}>
      <Show when={setup()?.complete} fallback={<Setup api={setupAPI} onConcurrentComplete={loadSetup} onComplete={result => { setStartNotice(result.start_error || ''); setSetup({ complete: true }); }} />}>
        <Show when={startNotice()}><p class="connection notice" role="alert">Game setup was saved, but the server did not start: {startNotice()}</p></Show>
        <Dashboard mode={auth().mode} basicNotice={basicNotice()} onUnauthorized={handleUnauthorized} recheckAuth={recheckAuth} />
      </Show>
    </Show>
  </Show>;
}
