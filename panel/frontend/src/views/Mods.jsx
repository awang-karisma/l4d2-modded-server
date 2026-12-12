import { createEffect, createMemo, createSignal, For, Show } from 'solid-js';
import { errorText } from '../panel';

const encoder = new TextEncoder();
const decoder = new TextDecoder();
const sourceExtensions = /\.(sp|inc)$/i;
const installRoots = ['addons/sourcemod/plugins/', 'addons/sourcemod/configs/', 'addons/sourcemod/gamedata/', 'addons/sourcemod/translations/', 'addons/sourcemod/extensions/', 'cfg/sourcemod/'];

function encodeBase64(bytes) {
  let binary = '';
  for (let offset = 0; offset < bytes.length; offset += 0x8000) {
    binary += String.fromCharCode(...bytes.subarray(offset, offset + 0x8000));
  }
  return btoa(binary);
}

function decodeBase64(content) {
  const binary = atob(content || '');
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return decoder.decode(bytes);
}

function relativeFiles(fileList) {
  const files = [...fileList];
  const root = files.length && files.every(file => file.webkitRelativePath)
    ? files[0].webkitRelativePath.split('/')[0]
    : '';
  return files.map(file => {
    const path = file.webkitRelativePath || file.name;
    return { file, path: root && path.startsWith(`${root}/`) ? path.slice(root.length + 1) : path };
  });
}

const MAX_UPLOAD_BYTES = 32 * 1024 * 1024;
function ensureRequestFits(files) {
  if (encoder.encode(JSON.stringify({ files })).length > MAX_UPLOAD_BYTES) {
    throw new Error('Selected files exceed the 32 MiB upload limit. Choose fewer or smaller files.');
  }
}

export default function Mods(props) {
  const p = props.panel;
  const [feedback, setFeedback] = createSignal('');
  const [tone, setTone] = createSignal('');
  const [workspaceFiles, setWorkspaceFiles] = createSignal(null);
  const [workspaceError, setWorkspaceError] = createSignal('');
  const [workspaceBusy, setWorkspaceBusy] = createSignal(false);
  const [selectedSource, setSelectedSource] = createSignal('');
  const [sourceDraft, setSourceDraft] = createSignal('');
  const [sourceOriginal, setSourceOriginal] = createSignal('');
  const [sourceBusy, setSourceBusy] = createSignal(false);
  const [compileBusy, setCompileBusy] = createSignal(false);
  const [compileSource, setCompileSource] = createSignal('');
  const [diagnostics, setDiagnostics] = createSignal('');
  const [installFiles, setInstallFiles] = createSignal([]);
  const [installRoot, setInstallRoot] = createSignal('addons/sourcemod/plugins');
  const [installBusy, setInstallBusy] = createSignal(false);
  const [removeBusy, setRemoveBusy] = createSignal('');
  const [nativeFiles, setNativeFiles] = createSignal([]);
  const [nativeSelection, setNativeSelection] = createSignal([]);
  const [nativeRoot, setNativeRoot] = createSignal('');
  const [nativeBusy, setNativeBusy] = createSignal(false);
  let nativePicker;
  let nativeFolderPicker;
  let sourcePicker;
  let packagePicker;
  let sourceFilePicker;
  let packageFilePicker;
  let workspaceAutoLoadStarted = false;

  const notify = (text, nextTone = '') => { setFeedback(text); setTone(nextTone); };
  const mods = () => p.data.mods?.mods;
  const sourceList = createMemo(() => (workspaceFiles() || []).filter(file => sourceExtensions.test(file.path)));
  const sourceDirty = () => sourceDraft() !== sourceOriginal();
  const message = () => p.errors.mods ? `Mod inventory unavailable: ${p.errors.mods}` : !mods() ? 'Reading installed mods…' : !mods().length ? 'No mods installed yet.' : '';
  const applyDisabled = () => p.busy() || !!p.errors.mods || !['running', 'stopped', 'crashed'].includes(!p.errors.status && p.data.status?.state) || (p.data.workshop?.jobs || []).some(job => ['queued', 'running'].includes(job.state));
  const restart = () => p.action('server', { action: 'restart' }, notify, 'Restarting the game…', 'Game process restarted.', ['status', 'mods']);

  createEffect(() => {
    if (!props.active()) return;
    p.load('mods');
    if (!workspaceAutoLoadStarted) {
      workspaceAutoLoadStarted = true;
      loadWorkspace();
      loadNativeAddons();
    }
  });

  async function loadWorkspace() {
    if (workspaceBusy()) return;
    setWorkspaceBusy(true);
    setWorkspaceError('');
    try {
      const result = await p.api('plugin-build/workspace');
      setWorkspaceFiles(result.files || []);
      if (!compileSource() || !(result.files || []).some(file => file.path === compileSource())) {
        setCompileSource((result.files || []).find(file => file.path.toLowerCase().endsWith('.sp'))?.path || '');
      }
    } catch (error) { setWorkspaceError(errorText(error)); }
    finally { setWorkspaceBusy(false); }
  }

  async function loadNativeAddons() {
    try { setNativeFiles((await p.api('native-addons')).files || []); }
    catch (error) { notify(`Could not load native add-ons: ${errorText(error)}`, 'error'); }
  }

  async function installNativeAddons() {
    const entries = nativeSelection();
    if (!entries.length || nativeBusy()) return;
    const root = nativeRoot().trim().replace(/^\/+|\/+$/g, '');
    setNativeBusy(true);
    try {
      const files = await Promise.all(entries.map(async ({ file, path }) => ({
        path: path.startsWith('addons/') ? path.slice(7) : [root, path].filter(Boolean).join('/'),
        content: encodeBase64(new Uint8Array(await file.arrayBuffer())),
      })));
      ensureRequestFits(files);
      await p.api('native-addons', { files });
      setNativeSelection([]);
      await loadNativeAddons();
      await p.refresh('mods');
      notify('Native add-on files saved. Restart the game to synchronize them.');
    } catch (error) { notify(errorText(error), 'error'); }
    finally { setNativeBusy(false); }
  }

  async function removeNativeAddon(file) {
    if (nativeBusy() || !confirm(`Remove managed add-on file ${file.path}?`)) return;
    setNativeBusy(true);
    try {
      await p.api('native-addons/remove', { path: file.path });
      await loadNativeAddons();
      await p.refresh('mods');
      notify(`${file.path} removed. Restart the game to synchronize the removal.`);
    } catch (error) { notify(errorText(error), 'error'); }
    finally { setNativeBusy(false); }
  }

  async function uploadSourceFiles(fileList) {
    const entries = relativeFiles(fileList);
    if (!entries.length || workspaceBusy()) return;
    const invalid = entries.find(entry => !sourceExtensions.test(entry.path) || entry.path.startsWith('/') || entry.path.split('/').includes('..'));
    if (invalid) { notify(`${invalid.path}: choose SourcePawn .sp and include .inc files under the selected workspace folder.`, 'error'); return; }
    if (sourceDirty() && !confirm(`Discard unsaved changes to ${selectedSource()} before uploading new files?`)) return;
    setWorkspaceBusy(true);
    setWorkspaceError('');
    notify('Adding source files…', 'wait');
    try {
      const files = await Promise.all(entries.map(async ({ file, path }) => ({ path, content: encodeBase64(new Uint8Array(await file.arrayBuffer())) })));
      ensureRequestFits(files);
      const result = await p.api('plugin-build/workspace', { files });
      setWorkspaceFiles(result.files || []);
      const firstMain = entries.find(entry => entry.path.toLowerCase().endsWith('.sp'))?.path;
      if (firstMain) { setCompileSource(firstMain); await openSource(firstMain); }
      notify(`${entries.length} source ${entries.length === 1 ? 'file' : 'files'} added to the persistent scripting workspace.`);
    } catch (error) { notify(errorText(error), 'error'); }
    finally { setWorkspaceBusy(false); }
  }

  async function openSource(path) {
    if (sourceDirty() && !confirm(`Discard unsaved changes to ${selectedSource()} and open ${path}?`)) return;
    setSourceBusy(true);
    try {
      const result = await p.api(`plugin-build/file?path=${encodeURIComponent(path)}`);
      const content = decodeBase64(result.content);
      setSelectedSource(path);
      setSourceDraft(content);
      setSourceOriginal(content);
    } catch (error) { notify(`Could not open ${path}: ${errorText(error)}`, 'error'); }
    finally { setSourceBusy(false); }
  }

  async function saveSource() {
    if (!selectedSource() || sourceBusy() || !sourceDirty()) return;
    setSourceBusy(true);
    notify(`Saving ${selectedSource()}…`, 'wait');
    try {
      const files = [{ path: selectedSource(), content: encodeBase64(encoder.encode(sourceDraft())) }];
      ensureRequestFits(files);
      const result = await p.api('plugin-build/workspace', { files });
      setWorkspaceFiles(result.files || []);
      setSourceOriginal(sourceDraft());
      notify(`${selectedSource()} saved.`);
    } catch (error) { notify(errorText(error), 'error'); }
    finally { setSourceBusy(false); }
  }

  async function compilePlugin() {
    if (!compileSource() || compileBusy() || sourceBusy() || sourceDirty()) return;
    setCompileBusy(true);
    setDiagnostics('');
    notify(`Compiling ${compileSource()}…`, 'wait');
    try {
      const result = await p.api('plugin-build/compile', { source: compileSource() });
      setDiagnostics(result.diagnostics || 'Compilation completed without diagnostics.');
      notify(`${result.plugin} compiled and installed. Existing disabled state is preserved.`, '');
      await p.refresh('mods');
    } catch (error) {
      setDiagnostics(error.diagnostics || '');
      notify(error.message || errorText(error), 'error');
    } finally { setCompileBusy(false); }
  }

  async function installPackage() {
    const entries = installFiles();
    if (!entries.length || installBusy()) return;
    const invalidPath = entries.find(({ path }) => path.startsWith('/') || path.split('/').includes('..'));
    if (invalidPath) { notify(`Invalid package path: ${invalidPath.path}`, 'error'); return; }
    const root = installRoot().trim().replace(/^\/+|\/+$/g, '');
    if (root.split('/').includes('..') || !installRoots.some(allowed => `${root}/`.startsWith(allowed) || allowed.startsWith(`${root}/`))) {
      notify('Choose an install directory under addons/sourcemod (plugins, configs, gamedata, translations, or extensions) or cfg/sourcemod.', 'error');
      return;
    }
    setInstallBusy(true);
    notify('Installing package files…', 'wait');
    try {
      const files = await Promise.all(entries.map(async ({ file, path }) => ({ path: installRoots.some(rootPath => path.startsWith(rootPath)) ? path : `${root}/${path}`, content: encodeBase64(new Uint8Array(await file.arrayBuffer())) })));
      ensureRequestFits(files);
      const result = await p.api('plugin-build/install', { files });
      setInstallFiles([]);
      if (packagePicker) packagePicker.value = '';
      notify(`Installed ${result.installed?.length || files.length} package ${files.length === 1 ? 'file' : 'files'}. Restart the game to load plugin changes.`);
      await p.refresh('mods');
    } catch (error) { notify(errorText(error), 'error'); }
    finally { setInstallBusy(false); }
  }

  function chooseInstallFiles(fileList) {
    const entries = relativeFiles(fileList);
    const first = entries[0]?.path || '';
    const roots = installRoots.filter(root => first.startsWith(root));
    if (roots.length) setInstallRoot(roots[0].replace(/\/$/, ''));
    setInstallFiles(entries);
  }

  async function removePlugin(item) {
    if (removeBusy() || !confirm(`Remove managed plugin ${item.name}? This deletes its SMX file.`)) return;
    setRemoveBusy(item.name);
    try {
      await p.api('plugin-build/remove', { name: item.name });
      notify(`${item.name} removed. Restart the game to unload it.`);
      await p.refresh('mods');
    } catch (error) { notify(errorText(error), 'error'); }
    finally { setRemoveBusy(''); }
  }

  return <section id="view-mods" aria-labelledby="title-mods" hidden={!props.active()}>
    <header class="view-heading"><div><h1 id="title-mods">Mods</h1><p>Compile SourcePawn, install plugin packages, and manage installed add-ons and plugins.</p></div><button type="button" disabled={p.loading.mods || workspaceBusy()} onClick={() => { p.load('mods'); loadWorkspace(); loadNativeAddons(); }}>Refresh</button></header>
    <Show when={p.data.mods?.pending_restart}><div class="apply-strip"><div><strong>Restart required</strong><p>Plugin and add-on changes are saved on disk. Start or restart the game to load them.</p></div><button type="button" class="primary" disabled={applyDisabled()} onClick={restart}>Apply &amp; restart</button></div></Show>
    <p class="feedback" role="status" data-tone={tone()}>{feedback()}</p>

    <section class="plugin-build" aria-labelledby="title-plugin-build">
      <div class="plugin-build-heading"><div><h2 id="title-plugin-build">Build from SourcePawn</h2><p>Choose <code>.sp</code> source files and required <code>.inc</code> include dependencies. Files are saved in the persistent scripting workspace, independent of temporary directories.</p></div><div class="plugin-picker-actions"><button type="button" disabled={workspaceBusy() || sourceBusy() || compileBusy()} onClick={() => sourceFilePicker?.click()}>Add files</button><button type="button" disabled={workspaceBusy() || sourceBusy() || compileBusy()} onClick={() => sourcePicker?.click()}>Add folder</button></div></div>
      <input ref={sourceFilePicker} class="visually-hidden" type="file" multiple accept=".sp,.inc" onChange={e => { uploadSourceFiles(e.currentTarget.files); e.currentTarget.value = ''; }} />
      <input ref={sourcePicker} class="visually-hidden" type="file" multiple webkitdirectory directory onChange={e => { uploadSourceFiles(e.currentTarget.files); e.currentTarget.value = ''; }} />
      <Show when={workspaceError()}><p class="empty" role="alert" data-tone="error">Source workspace unavailable: {workspaceError()} <button type="button" disabled={workspaceBusy()} onClick={loadWorkspace}>Retry</button></p></Show>
      <Show when={!workspaceError()}>
        <Show when={workspaceFiles()?.length} fallback={<p class="empty">No source files in the scripting workspace. Add a folder with a plugin <code>.sp</code> file and its include dependencies.</p>}>
          <div class="plugin-source-layout">
            <div class="plugin-source-browser"><div class="plugin-source-list-head"><strong>Workspace files</strong><span class="annotation">{sourceList().length} source / include files</span></div><ul class="plugin-source-list" aria-label="SourcePawn workspace files"><For each={sourceList()}>{file => <li><button type="button" class="plugin-source-file" aria-current={selectedSource() === file.path ? 'true' : undefined} disabled={sourceBusy()} onClick={() => openSource(file.path)}><span>{file.path}</span><span class="annotation">{file.size} B</span></button></li>}</For></ul></div>
            <div class="plugin-source-editor"><Show when={selectedSource()} fallback={<p class="empty">Select a source or include file to inspect or edit it.</p>}>
              <div class="plugin-editor-head"><strong>{selectedSource()}</strong><span class="annotation">{sourceBusy() ? 'Loading…' : sourceDirty() ? 'Unsaved edits' : 'Saved'}</span></div>
              <textarea aria-label={`Source contents: ${selectedSource()}`} spellcheck="false" value={sourceDraft()} disabled={sourceBusy()} onInput={e => setSourceDraft(e.currentTarget.value)} />
              <div class="plugin-editor-actions"><button type="button" disabled={sourceBusy() || !sourceDirty()} onClick={saveSource}>{sourceBusy() ? 'Saving…' : 'Save source'}</button></div>
            </Show></div>
          </div>
          <div class="plugin-compile-controls"><label for="plugin-source-entry">Compile source</label><select id="plugin-source-entry" value={compileSource()} disabled={compileBusy() || sourceBusy()} onChange={e => setCompileSource(e.currentTarget.value)}><For each={sourceList().filter(file => file.path.toLowerCase().endsWith('.sp'))}>{file => <option value={file.path}>{file.path}</option>}</For></select><button type="button" class="primary" disabled={!compileSource() || compileBusy() || sourceBusy() || sourceDirty()} onClick={compilePlugin}>{compileBusy() ? 'Compiling…' : 'Compile & install'}</button></div>
          <Show when={diagnostics()}><pre class="plugin-diagnostics" aria-label="Compiler diagnostics">{diagnostics()}</pre></Show>
        </Show>
      </Show>
    </section>

    <section class="plugin-install" aria-labelledby="title-plugin-install">
      <div class="plugin-build-heading"><div><h2 id="title-plugin-install">Install prebuilt package</h2><p>Choose individual files or a folder. Folder paths are preserved relative to the selected directory; package paths must be under the SourceMod or cfg/sourcemod directories.</p></div><div class="plugin-picker-actions"><button type="button" disabled={installBusy()} onClick={() => packageFilePicker?.click()}>Add files</button><button type="button" disabled={installBusy()} onClick={() => packagePicker?.click()}>Add folder</button></div></div>
      <input ref={packageFilePicker} class="visually-hidden" type="file" multiple onChange={e => { chooseInstallFiles(e.currentTarget.files); e.currentTarget.value = ''; }} />
      <input ref={packagePicker} class="visually-hidden" type="file" multiple webkitdirectory directory onChange={e => { chooseInstallFiles(e.currentTarget.files); e.currentTarget.value = ''; }} />
      <div class="plugin-install-controls"><label for="plugin-install-root">Install directory</label><select id="plugin-install-root" value={installRoot()} disabled={installBusy()} onChange={e => setInstallRoot(e.currentTarget.value)}><option value="addons/sourcemod/plugins">addons/sourcemod/plugins</option><option value="addons/sourcemod/configs">addons/sourcemod/configs</option><option value="addons/sourcemod/gamedata">addons/sourcemod/gamedata</option><option value="addons/sourcemod/translations">addons/sourcemod/translations</option><option value="addons/sourcemod/extensions">addons/sourcemod/extensions</option><option value="cfg/sourcemod">cfg/sourcemod</option></select><span class="annotation">{installFiles().length ? `${installFiles().length} selected` : 'No files selected'}</span><button type="button" class="primary" disabled={!installFiles().length || installBusy()} onClick={installPackage}>{installBusy() ? 'Installing…' : 'Install files'}</button></div>
      <Show when={installFiles().length}><ul class="plugin-package-preview" aria-label="Selected package files"><For each={installFiles()}>{entry => <li><code>{entry.path}</code><span class="annotation">{entry.file.size} B</span></li>}</For></ul></Show>
    </section>

    <section class="plugin-install" aria-labelledby="title-native-addons">
      <div class="plugin-build-heading"><div><h2 id="title-native-addons">Native add-on files</h2><p>Install files such as <code>.so</code> and <code>.vdf</code> under the game’s addons directory. Existing game and framework files are never replaced.</p></div><div class="plugin-picker-actions"><button type="button" disabled={nativeBusy()} onClick={() => nativePicker?.click()}>Add files</button><button type="button" disabled={nativeBusy()} onClick={() => nativeFolderPicker?.click()}>Add folder</button></div></div>
      <input ref={nativePicker} class="visually-hidden" type="file" multiple onChange={e => { setNativeSelection(relativeFiles(e.currentTarget.files)); e.currentTarget.value = ''; }} />
      <input ref={nativeFolderPicker} class="visually-hidden" type="file" multiple webkitdirectory directory onChange={e => { setNativeSelection(relativeFiles(e.currentTarget.files)); e.currentTarget.value = ''; }} />
      <div class="plugin-install-controls"><label for="native-root">Directory within addons</label><input id="native-root" value={nativeRoot()} placeholder="addons root" disabled={nativeBusy()} onInput={e => setNativeRoot(e.currentTarget.value)} /><button type="button" class="primary" disabled={!nativeSelection().length || nativeBusy()} onClick={installNativeAddons}>Install selected files</button></div>
      <Show when={nativeSelection().length}><ul class="plugin-package-preview" aria-label="Selected native add-on files"><For each={nativeSelection()}>{entry => <li><code>{entry.path}</code><span class="annotation">{entry.file.size} B</span></li>}</For></ul></Show>
      <h3>Managed native files</h3><Show when={nativeFiles().length} fallback={<p class="empty">No managed native add-on files.</p>}><ul class="plugin-package-preview" aria-label="Managed native add-on files"><For each={nativeFiles()}>{file => <li><code>{file.path}</code><button type="button" disabled={nativeBusy()} aria-label={`Remove ${file.path}`} onClick={() => removeNativeAddon(file)}>Remove</button></li>}</For></ul></Show>
    </section>

    <section class="installed-plugins" aria-labelledby="title-installed-plugins">
      <div class="plugin-build-heading"><div><h2 id="title-installed-plugins">Installed mods and plugins</h2><p>Enable or disable managed items; remove a managed SourceMod plugin when it is no longer needed.</p></div><button type="button" disabled={p.loading.mods} onClick={() => p.load('mods')}>Refresh</button></div>
      <Show when={message()}><p class="empty" role="status" data-tone={p.errors.mods ? 'error' : ''}>{message()}</p></Show>
      <ul class="ledger" aria-label="Installed mods"><For each={mods() || []}>{(item, index) => <li><span class="annotation" aria-hidden="true">{String(index() + 1).padStart(2, '0')}</span><div class="identity"><strong>{item.name}</strong><small>{item.kind === 'vpk' ? 'VPK add-on' : 'SourceMod plugin'} / {item.enabled ? 'Enabled' : 'Disabled'}</small></div><Show when={item.managed} fallback={<span class="annotation">Installed only</span>}><div class="plugin-row-actions"><button type="button" data-name={item.name} data-kind={item.kind} disabled={p.busy() || !!p.errors.mods || removeBusy() === item.name} aria-label={`${item.enabled ? 'Disable' : 'Enable'} ${item.name}`} onClick={() => p.action('mods', { kind: item.kind, name: item.name, enabled: !item.enabled }, notify, `Saving ${item.name}…`, `${item.name}: change saved.`, ['mods'])}>{item.enabled ? 'Disable' : 'Enable'}</button><Show when={item.kind !== 'vpk'}><button type="button" class="plugin-remove" disabled={!!removeBusy()} aria-label={`Remove ${item.name}`} onClick={() => removePlugin(item)}>{removeBusy() === item.name ? 'Removing…' : 'Remove'}</button></Show></div></Show></li>}</For></ul>
    </section>
  </section>;
}
