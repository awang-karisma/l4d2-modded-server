import { createSignal, For, Show } from 'solid-js';
import { createStore, produce } from 'solid-js/store';
import { errorText } from '../panel';

const adminMenuPath = 'addons/sourcemod/configs/adminmenu_custom.txt';

const types = [
  ['player', 'Connected players'], ['groupplayer', 'Groups and players'], ['group', 'Configured groups'],
  ['mapcycle', 'Maps from mapcycle'], ['list', 'Fixed choices'], ['onoff', 'On / off'],
];
const methods = [
  ['userid', '#userid (SourceMod target)'], ['userid2', 'Userid without #'], ['clientid', 'Client slot'],
  ['steamid', 'Steam ID'], ['ip', 'IP address'],
];
const playerStep = type => type === 'player' || type === 'groupplayer';
const blankItem = () => ({name:'', command:'', admin:'', execute:'player', steps:[]});
const blankStep = type => ({type, title:'', method:playerStep(type) ? 'userid' : '', path:'', options:type === 'list' ? [{value:'',label:'',admin:''}] : []});
const builtIn = name => ['PlayerCommands', 'ServerCommands', 'VotingCommands'].includes(name);

function TextField(props) {
  return <label>{props.label}
    <input type="text" value={props.value ?? ''} maxlength={props.max} placeholder={props.placeholder}
      required={props.required} spellcheck="false" onInput={event => props.change(event.currentTarget.value)}
      onInvalid={event => {
        for (let node = event.currentTarget.closest('details'); node; node = node.parentElement?.closest('details')) node.open = true;
      }} />
  </label>;
}

export default function AdminMenu(props) {
  const standalone = !!props.standalone;
  const fileEndpoint = standalone ? 'panel-menus/file' : 'admin-menu';
  const [menu, setMenu] = createStore({id:'', title:'', command:'', admin:'', enabled:true, direct:false, categories:[]});
  const [files, setFiles] = createSignal([]);
  const [newID, setNewID] = createSignal('');
  const [revision, setRevision] = createSignal('');
  const [starter, setStarter] = createSignal(false);
  const [dirty, setDirty] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [reloading, setReloading] = createSignal(false);
  const [message, setMessage] = createSignal('');
  const [error, setError] = createSignal('');
  const canReload = () => props.panel.running() && !dirty() && !starter() && !busy();
  const update = fn => { setMenu(produce(fn)); setDirty(true); setMessage(''); };
  function apply(result) {
    if (standalone) {
      const {id, title, command, admin, enabled, direct} = result;
      setMenu({id, title, command, admin, enabled, direct});
    }
    setMenu('categories', result.categories.map(category => ({...category, items:(category.items || []).map(item => ({
      ...item, execute:item.menu ? '' : item.execute || 'player', steps:(item.steps || []).map(step => ({...step, type:step.type || 'list', options:step.options || []})),
    }))})));
    setRevision(result.revision);
    setStarter(standalone ? !result.exists : result.starter);
    setDirty(false);
  }
  async function load(id = menu.id) {
    if (busy()) return;
    setBusy(true); setError(''); setMessage('');
    try {
      if (standalone) {
        const next = (await props.panel.api('panel-menus')).menus;
        setFiles(next);
        id ||= next[0]?.id;
        if (!id) return;
        apply(await props.panel.api(`${fileEndpoint}?id=${encodeURIComponent(id)}`));
        setNewID('');
      } else {
        apply(await props.panel.api(fileEndpoint));
      }
    }
    catch (failure) { setError(errorText(failure)); }
    finally { setBusy(false); }
  }
  async function save(event) {
    event.preventDefault();
    if (busy() || (!dirty() && !starter())) return;
    setBusy(true); setError('');
    try {
      const body = standalone ? {...menu, revision:revision()} : {revision:revision(), categories:menu.categories};
      const saved = await props.panel.api(fileEndpoint, body);
      apply(saved);
      if (standalone) {
        const {id, title, command, enabled} = saved;
        setFiles(current => [...current.filter(file => file.id !== id), {id, title, command, enabled}].sort((a,b) => a.id.localeCompare(b.id)));
      }
      setMessage(props.panel.running() ? 'Saved. Reload the in-game menu to apply your changes.' : 'Saved. The menu will load when the game server starts.');
      props.panel.load('plugin-configs');
    } catch (failure) { setError(errorText(failure)); }
    finally { setBusy(false); }
  }
  async function reloadMenu() {
    if (!canReload()) return;
    setBusy(true); setReloading(true); setError(''); setMessage('');
    try {
      const path = standalone ? `addons/sourcemod/configs/panel_menus/${menu.id}.txt` : adminMenuPath;
      const plugin = standalone ? 'l4d2_panel_menus.smx' : 'adminmenu.smx';
      await props.panel.api('plugin-configs/reload', {path, target:'plugin', plugin});
      setMessage(standalone ? 'Reload command sent. Check Console for the result, then reopen the menu in game.' : 'Reload command sent. Check Console for the result, then reopen !admin.');
    } catch (failure) { setError(errorText(failure)); }
    finally { setReloading(false); setBusy(false); }
  }

  return <details class="admin-menu" onToggle={e => { if (e.currentTarget.open && !revision() && !error()) load(); }}>
    <summary>{standalone ? 'Standalone in-game menus' : 'In-game admin menu'}</summary>
    <p>{standalone ? 'Edit independent menus and their opening commands.' : 'Edit the menu admins see in !admin.'} Each command can prompt for arguments in order: use <code>#1</code> for a quoted value or <code>@1</code> for an unquoted value.</p>
    <Show when={standalone}>
      <fieldset class="panel-menu-picker" disabled={busy() || dirty()}>
        <legend class="visually-hidden">Select a standalone menu file</legend>
        <div class="admin-menu-fields">
          <label>Menu file<select value={menu.id} onChange={e => { if (e.currentTarget.value) load(e.currentTarget.value); }}>
            <option value="">Select a file</option>
            <Show when={starter() && menu.id && !files().some(file => file.id === menu.id)}><option value={menu.id}>{menu.id}.txt (new)</option></Show>
            <For each={files()}>{file => <option value={file.id}>{file.id}.txt{file.error ? ' (invalid)' : file.enabled ? '' : ' (disabled)'}</option>}</For>
          </select></label>
          <TextField label="New menu ID" value={newID()} max="32" placeholder="community" change={setNewID} />
        </div>
        <button type="button" disabled={!newID().trim()} onClick={() => load(newID().trim())}>Open or create menu</button>
      </fieldset>
    </Show>
    <Show when={!standalone && starter()}><p>The starter uses <code>sm_respawn</code>. Install and enable a plugin that provides it before using the player picker in game.</p></Show>
    <Show when={error()}><p role="alert" data-tone="error" class="feedback">{error()}</p></Show>
    <Show when={!revision()}>
      <Show when={busy()} fallback={<button type="button" onClick={() => load()}>{standalone ? 'Refresh menu files' : 'Load menu'}</button>}><p role="status">Loading menu…</p></Show>
    </Show>
    <Show when={revision()}>
      <form onSubmit={save}>
        <fieldset disabled={busy()}>
          <legend class="visually-hidden">Custom menu categories</legend>
          <Show when={standalone}>
            <div class="admin-menu-fields">
              <TextField label="Menu title" value={menu.title} max="63" required change={value => update(d => { d.title = value; })} />
              <TextField label="Opening command" value={menu.command} max="31" placeholder="sm_rescue" change={value => update(d => { d.command = value; })} />
              <TextField label="Menu access command" value={menu.admin} max="29" placeholder="Blank allows all players" change={value => update(d => { d.admin = value; })} />
              <label>Menu layout<select value={menu.direct ? 'direct' : 'categories'} onChange={e => update(d => { d.direct = e.currentTarget.value === 'direct'; })}>
                <option value="categories">Browse categories</option>
                <option value="direct">Open argument picker directly</option>
              </select></label>
            </div>
            <label><input type="checkbox" checked={menu.enabled} onChange={e => update(d => { d.enabled = e.currentTarget.checked; })} /> Enable menu</label>
            <Show when={menu.direct}><p class="annotation">Opens the picker immediately. Configure one category, one command, and one argument menu.</p></Show>
            <p class="annotation"><code>panel_menus/{menu.id}.txt</code> · Leave the opening command blank to open this file only as a submenu.</p>
          </Show>
          <Show when={!menu.categories.length}><p class="empty">No custom categories. Add one to place commands in the in-game menu.</p></Show>
          <For each={menu.categories}>{(category, ci) => {
            const edit = fn => update(draft => fn(draft.categories[ci()]));
            return <details class="admin-menu-category" open>
              <summary><strong>{category.name || 'New category'}</strong> <span>{category.items.length} {category.items.length === 1 ? 'command' : 'commands'}</span></summary>
              <div class="admin-menu-fields">
                <TextField label="Category name" value={category.name} max="63" required change={value => edit(c => { c.name = value; })} />
                <Show when={standalone || !builtIn(category.name)}>
                  <TextField label="Category access command" value={category.admin} placeholder={standalone ? 'Inherits menu access' : 'sm_admin (default)'} max="29" change={value => edit(c => { c.admin = value; })} />
                </Show>
              </div>
              <Show when={!standalone}><p class="annotation">Use PlayerCommands, ServerCommands, or VotingCommands to add entries to a built-in category.</p></Show>
              <For each={category.items}>{(item, ii) => {
                const editItem = fn => edit(c => fn(c.items[ii()]));
                return <details class="admin-menu-item" open={ci() === 0 && ii() === 0 || !item.name}>
                  <summary><strong>{item.name || 'New entry'}</strong><code>{item.menu ? `${item.menu}.txt` : item.command}</code></summary>
                  <div class="admin-menu-fields">
                    <TextField label="Menu label" value={item.name} max="63" required change={value => editItem(i => { i.name = value; })} />
                    <Show when={standalone}>
                      <label>Action<select value={item.menu || ''} onChange={e => editItem(i => {
                        i.menu = e.currentTarget.value;
                        i.command = '';
                        i.execute = i.menu ? '' : 'player';
                        i.steps = [];
                      })}>
                        <option value="">Run a command</option>
                        <Show when={item.menu && !files().some(file => file.id === item.menu)}><option value={item.menu}>{item.menu}.txt (missing)</option></Show>
                        <For each={files().filter(file => file.id !== menu.id)}>{file => <option value={file.id}>Open {file.id}.txt</option>}</For>
                      </select></label>
                    </Show>
                    <Show when={!item.menu}>
                      <TextField label="Command template" value={item.command} placeholder="sm_respawn #1" max="254" required change={value => editItem(i => { i.command = value; })} />
                      <label>Execution<select value={item.execute} onChange={e => editItem(i => { i.execute = e.currentTarget.value; })}>
                        <option value="player">{standalone ? 'Run as clicking player' : 'Run as admin player'}</option><option value="server">Run as server</option>
                      </select></label>
                    </Show>
                    <TextField label="Item access command" value={item.admin} placeholder={standalone ? 'Inherits category access' : 'Defaults to the command name'} max="29" required={item.execute === 'server'} change={value => editItem(i => { i.admin = value; })} />
                  </div>
                  <Show when={item.execute === 'server'}><p class="feedback" data-tone="wait">Server execution bypasses the command’s own permission checks. Set an access command or override with the intended restrictions.</p></Show>
                  <For each={item.steps}>{(step, si) => {
                    const editStep = fn => editItem(i => fn(i.steps[si()]));
                    return <fieldset class="admin-menu-step">
                      <legend>Argument {si()+1} <code>#{si()+1}</code></legend>
                      <div class="admin-menu-fields">
                        <label>Choices<select value={step.type} onChange={e => editItem(i => {
                          const type = e.currentTarget.value;
                          i.steps[si()] = {...blankStep(type), title:step.title};
                        })}>
                          <For each={types}>{([value, label]) => <option value={value}>{label}</option>}</For>
                        </select></label>
                        <TextField label="Picker title" value={step.title} max="31" change={value => editStep(s => { s.title = value; })} />
                        <Show when={playerStep(step.type)}>
                          <label>Player value<select value={step.method} onChange={e => editStep(s => { s.method = e.currentTarget.value; })}>
                            <Show when={!methods.some(([value]) => value === step.method)}><option value={step.method}>Player name (select an ID to save)</option></Show>
                            <For each={methods}>{([value, label]) => <option value={value}>{label}</option>}</For>
                          </select></label>
                          <Show when={standalone}>
                            <label>Player state<select value={step.state || 'any'} onChange={e => editStep(s => { s.state = e.currentTarget.value; })}>
                              <option value="any">Any state</option><option value="alive">Alive</option><option value="dead">Dead</option>
                            </select></label>
                            <label>Player team<select value={step.team || 'any'} onChange={e => editStep(s => { s.team = e.currentTarget.value; })}>
                              <option value="any">Any team</option><option value="survivor">Survivors</option><option value="infected">Infected</option><option value="spectator">Spectators</option>
                            </select></label>
                          </Show>
                        </Show>
                        <Show when={step.type === 'mapcycle'}>
                          <TextField label="Mapcycle file" value={step.path} max="47" placeholder="mapcycle.txt (default)" change={value => editStep(s => { s.path = value; })} />
                        </Show>
                      </div>
                      <Show when={step.type === 'group' || step.type === 'groupplayer'}><p class="annotation">SourceMod reads the groups from <code>adminmenu_grouping.txt</code>.</p></Show>
                      <Show when={step.type === 'list'}>
                        <For each={step.options}>{(option, oi) => {
                          const editOption = (key, value) => editStep(s => { s.options[oi()][key] = value; });
                          return <div class="admin-menu-options">
                            <TextField label={`Choice ${oi()+1} value`} value={option.value} max="63" required change={v => editOption('value',v)} />
                            <TextField label="Choice label" value={option.label} max="63" change={v => editOption('label',v)} />
                            <TextField label="Choice access command" value={option.admin} max="29" change={v => editOption('admin',v)} />
                            <button type="button" onClick={() => editStep(s => { s.options.splice(oi(),1); })}>Remove choice</button>
                          </div>;
                        }}</For>
                        <button type="button" disabled={step.options.length >= 99} onClick={() => editStep(s => { s.options.push({value:'',label:'',admin:''}); })}>Add choice</button>
                      </Show>
                      <div class="admin-menu-actions"><button type="button" onClick={() => editItem(i => { i.steps.splice(si(),1); })}>Remove argument {si()+1}</button></div>
                    </fieldset>;
                  }}</For>
                  <div class="admin-menu-actions">
                    <Show when={!item.menu}><button type="button" disabled={item.steps.length >= 9} onClick={() => editItem(i => { i.steps.push(blankStep('player')); })}>Add argument menu</button></Show>
                    <button type="button" onClick={() => edit(c => { c.items.splice(ii(),1); })}>Remove {standalone ? 'entry' : 'command'}</button>
                  </div>
                </details>;
              }}</For>
              <div class="admin-menu-actions">
                <button type="button" onClick={() => edit(c => { c.items.push(blankItem()); })}>Add {standalone ? 'entry' : 'command'}</button>
                <button type="button" onClick={() => update(d => { d.categories.splice(ci(),1); })}>Remove category</button>
              </div>
            </details>;
          }}</For>
          <div class="admin-menu-actions">
            <button type="button" onClick={() => update(d => { d.categories.push({name:'',admin:'',items:[blankItem()]}); })}>Add category</button>
            <button type="button" onClick={() => load()}>{dirty() ? 'Discard draft and reload' : 'Reload file'}</button>
            <button class="primary" type="submit" disabled={!dirty() && !starter()}>Save menu</button>
            <button type="button" disabled={!canReload()} onClick={reloadMenu}>{reloading() ? 'Sending reload…' : 'Reload in-game menu'}</button>
          </div>
          <p class="annotation">Saving rewrites the file as KeyValues and removes comments. {dirty() || starter() ? 'Save before reloading.' : !props.panel.running() ? 'Start the game server to reload live.' : 'Reload the in-game menu to apply the saved file without restarting.'}</p>
        </fieldset>
      </form>
    </Show>
    <p class="feedback" data-tone="live" role="status">{message()}</p>
  </details>;
}
