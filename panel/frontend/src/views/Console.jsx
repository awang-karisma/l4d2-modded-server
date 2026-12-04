import { createEffect, createMemo, createSignal, For, Show } from 'solid-js';
import { errorText } from '../panel';

export function ConsoleLog(props) {
  const panel = props.panel;
  const [expanded, setExpanded] = createSignal(false);
  let scroll;
  let filterInput;
  let initialized = false;
  const lines = createMemo(() => {
    const source = panel.data.logs?.lines;
    if (!source) return null;
    const filter = panel.consoleFilter().trim().toLowerCase();
    return filter ? source.filter(line => line.toLowerCase().includes(filter)) : source;
  });
  const output = createMemo(() => lines()?.join('\n') || '');
  const message = () => panel.errors.logs ? `Console unavailable: ${panel.errors.logs}` : !lines() ? 'Loading console output…' : lines().length ? '' : panel.consoleFilter().trim() ? 'No matching console lines.' : 'No output yet. Start the server to see its console.';
  createEffect(() => {
    if (!props.active() || initialized || !output() || !scroll) return;
    queueMicrotask(() => {
      if (!initialized && props.active() && scroll) {
        scroll.scrollTop = scroll.scrollHeight;
        initialized = true;
      }
    });
  });
  createEffect(() => {
    output();
    if (!scroll || !panel.consoleAutoscroll()) return;
    const top = scroll.scrollTop;
    if (scroll.scrollHeight - top - scroll.clientHeight <= 16) queueMicrotask(() => {
      if (scroll && props.active() && panel.consoleAutoscroll() && scroll.scrollTop === top) scroll.scrollTop = scroll.scrollHeight;
    });
  });
  return <>
    <div class="console-toolbar">
      <Show when={props.commands}><button type="button" class="commands-filter-toggle" id="commands-filter-toggle" data-active={String(Boolean(panel.consoleFilter().trim()))} aria-expanded={String(expanded())} aria-controls="commands-filter-fields" onClick={() => { const next = !expanded(); setExpanded(next); if (next) filterInput?.focus(); }}>{panel.consoleFilter().trim() ? 'Filter active' : 'Filter'}</button></Show>
      <Show when={props.commands} fallback={<><label for={`${props.prefix}-filter`}>Filter</label><input ref={filterInput} type="search" id={`${props.prefix}-filter`} placeholder="Filter output lines..." autocomplete="off" value={panel.consoleFilter()} onInput={e => panel.setConsoleFilter(e.currentTarget.value)} /></>}><div class="commands-filter-fields" id="commands-filter-fields"><label for={`${props.prefix}-filter`}>Filter</label><input ref={filterInput} type="search" id={`${props.prefix}-filter`} placeholder="Filter output lines..." autocomplete="off" value={panel.consoleFilter()} onInput={e => panel.setConsoleFilter(e.currentTarget.value)} /></div></Show>
      <label class="console-toggle"><input type="checkbox" id={`${props.prefix}-autoscroll`} checked={panel.consoleAutoscroll()} onChange={e => panel.setConsoleAutoscroll(e.currentTarget.checked)} /> Auto-scroll</label>
      <button type="button" id={`${props.prefix}-clear`} onClick={() => panel.clearLogs()}>Clear</button>
    </div>
    <div ref={scroll} class="console-box" id={`${props.prefix}-scroll`} tabindex="0" aria-label="Live server console"><Show when={message()}><p class="empty" role="status" data-tone={panel.errors.logs ? 'error' : ''}>{message()}</p></Show><Show when={lines()?.length}><pre>{output()}</pre></Show></div>
  </>;
}

export default function Console(props) {
  const panel = props.panel;
  const [command, setCommand] = createSignal('');
  const [feedback, setFeedback] = createSignal('');
  const [tone, setTone] = createSignal('');
  const history = [];
  let historyIndex = -1;
  async function send(raw) {
    const value = raw.trim();
    if (!value || panel.commandExecuting()) return;
    if (history[history.length - 1] !== value) history.push(value);
    historyIndex = history.length;
    setFeedback(`Sending: ${value}…`); setTone('wait');
    try { await panel.api('console', { command: value }); setFeedback(`Sent: ${value}`); setTone(''); setCommand(''); }
    catch (error) { setFeedback(errorText(error)); setTone('error'); }
  }
  function keydown(event) {
    if (!['ArrowUp', 'ArrowDown'].includes(event.key) || !history.length) return;
    event.preventDefault();
    historyIndex = event.key === 'ArrowUp' ? Math.max(0, historyIndex === -1 ? history.length - 1 : historyIndex - 1) : Math.min(history.length, historyIndex + 1);
    setCommand(historyIndex < history.length ? history[historyIndex] : '');
  }
  createEffect(() => { if (props.active() && !panel.data.logs) panel.load('logs'); });
  return <section id="view-console" aria-labelledby="title-console" hidden={!props.active()}>
    <header class="view-heading"><div><h1 id="title-console">Console</h1><p>Live interactive server console.</p></div></header>
    <ConsoleLog panel={panel} prefix="console" active={props.active} />
    <form id="console-form" class="console-command-form" onSubmit={e => { e.preventDefault(); send(command()); }}><input type="text" id="console-input" name="command" placeholder="Enter server command (e.g. status, sm plugins list, meta list)..." autocomplete="off" spellcheck="false" required value={command()} onInput={e => setCommand(e.currentTarget.value)} onKeyDown={keydown} /><button type="submit" id="console-submit" class="primary" disabled={panel.commandExecuting()}>Send</button></form>
    <div class="console-chips" aria-label="Quick commands"><For each={['status', 'sm plugins list', 'meta list', 'version', 'stats']}>{chip => <button type="button" class="chip" disabled={panel.commandExecuting()} onClick={() => { setCommand(chip); send(chip); }}>{chip}</button>}</For></div><p class="feedback" role="status" data-tone={tone()}>{feedback()}</p>
  </section>;
}
