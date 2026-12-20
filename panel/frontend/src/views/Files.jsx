import { createEffect, createMemo, createSignal, For, Show } from 'solid-js';
import { errorText } from '../panel';
import { bytes } from './Maps';
import AdminMenu from './AdminMenu';

const scopes = [
  ['all', 'All'],
  ['cfg', 'Server config'],
  ['cfg/sourcemod', 'cfg/sourcemod'],
  ['addons/sourcemod/configs', 'addons/sourcemod/configs'],
];

const sourceMeta = {
  panel: { label: 'Panel', title: 'Modified via panel and persisted by supervisor', tone: 'panel' },
  overlay: { label: 'Overlay', title: 'Provided by mods overlay directory', tone: 'overlay' },
  game: { label: 'Server', title: 'Present in live game directory', tone: 'game' },
};

const utf8Encoder = new TextEncoder();

function buildTree(files) {
  const roots = new Map();
  for (const scopeId of ['cfg', 'cfg/sourcemod', 'addons/sourcemod/configs']) {
    roots.set(scopeId, { name: scopeId, path: scopeId, dirs: new Map(), files: [] });
  }
  for (const file of files) {
    const root = roots.get(file.scope);
    if (!root) continue;
    const rel = file.path.slice(file.scope.length + 1);
    const parts = rel.split('/');
    let node = root;
    let currentPath = file.scope;
    for (let i = 0; i < parts.length - 1; i++) {
      const segment = parts[i];
      currentPath += '/' + segment;
      if (!node.dirs.has(segment)) {
        node.dirs.set(segment, { name: segment, path: currentPath, dirs: new Map(), files: [] });
      }
      node = node.dirs.get(segment);
    }
    node.files.push(file);
  }
  function finalize(node) {
    const dirs = [...node.dirs.values()]
      .sort((a, b) => a.name.localeCompare(b.name))
      .map(finalize);
    const sortedFiles = [...node.files].sort((a, b) => a.name.localeCompare(b.name));
    const count = sortedFiles.length + dirs.reduce((sum, d) => sum + d.count, 0);
    return { name: node.name, path: node.path, dirs, files: sortedFiles, count };
  }
  return [...roots.values()].map(finalize).filter(root => root.count > 0);
}

function FolderIcon() {
  return (
    <svg class="files-icon" viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.4" aria-hidden="true">
      <path d="M1.75 3.5h4.2l1.3 1.5h7v7.5h-12.5z" />
    </svg>
  );
}

function FileIcon() {
  return (
    <svg class="files-icon" viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.4" aria-hidden="true">
      <path d="M3.25 1.75h6.25l3.25 3.25v9.25h-9.5z" />
      <path d="M9.5 1.75v3.25h3.25" />
    </svg>
  );
}

function ChevronIcon() {
  return (
    <svg class="files-chevron" viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true">
      <path d="M6 3.5l4.5 4.5-4.5 4.5" />
    </svg>
  );
}

export default function Files(props) {
  const p = props.panel;
  const [scope, setScope] = createSignal('all');
  const [search, setSearch] = createSignal('');
  const [collapsed, setCollapsed] = createSignal({});
  const [selectedPath, setSelectedPath] = createSignal('');
  const [openFile, setOpenFile] = createSignal(null);
  const [draft, setDraft] = createSignal('');
  const [fileLoading, setFileLoading] = createSignal(false);
  const [fileError, setFileError] = createSignal('');
  const [saving, setSaving] = createSignal(false);
  const [reloading, setReloading] = createSignal(false);
  const [selectedPlugin, setSelectedPlugin] = createSignal('');
  const [feedback, setFeedback] = createSignal('');
  const [tone, setTone] = createSignal('');
  const [wordWrap, setWordWrap] = createSignal(false);
  let textareaRef;
  let gutterRef;
  let fileRequestSeq = 0;

  const allFiles = () => p.data['plugin-configs']?.files || [];
  const enabledPlugins = () => p.data['plugin-configs']?.plugins || [];
  const maxBytes = () => p.data['plugin-configs']?.max_bytes || 512 * 1024;
  const filtered = createMemo(() => {
    const q = search().trim().toLowerCase();
    const s = scope();
    return allFiles().filter(file =>
      (s === 'all' || file.scope === s) &&
      (!q || file.path.toLowerCase().includes(q))
    );
  });
  const tree = createMemo(() => buildTree(filtered()));
  const dirty = createMemo(() => !!openFile() && draft() !== openFile().content);
  const draftBytes = createMemo(() => utf8Encoder.encode(draft()).length);
  const overLimit = createMemo(() => draftBytes() > maxBytes());
  const lineCount = createMemo(() => {
    const text = draft();
    if (!text) return 1;
    let count = 1;
    for (let i = 0; i < text.length; i++) {
      if (text.charCodeAt(i) === 10) count++;
    }
    return count;
  });
  const lineNumbers = createMemo(() => {
    const n = lineCount();
    const lines = new Array(n);
    for (let i = 0; i < n; i++) lines[i] = String(i + 1);
    return lines.join('\n');
  });

  const listMessage = () =>
    p.errors['plugin-configs'] && !p.data['plugin-configs']
      ? `Config file list unavailable: ${p.errors['plugin-configs']}`
      : !p.data['plugin-configs']
        ? 'Scanning config files…'
        : !allFiles().length
          ? 'No editable server or plugin config files found.'
          : !filtered().length
            ? 'No config files match your filter.'
            : '';

  createEffect(() => {
    if (props.active()) p.load('plugin-configs');
  });

  async function loadFile(targetPath, { force = false } = {}) {
    if (!targetPath) return;
    if (!force && selectedPath() === targetPath && openFile() && !fileError()) return;
    const seq = ++fileRequestSeq;
    setSelectedPath(targetPath);
    setFileLoading(true);
    setFileError('');
    setFeedback('');
    setTone('');
    try {
      const payload = await p.api(`plugin-configs/file?path=${encodeURIComponent(targetPath)}`);
      if (seq !== fileRequestSeq) return;
      setOpenFile(payload);
      setDraft(payload.content);
      setSelectedPlugin(payload.suggested_plugin || '');
      if (gutterRef && textareaRef) gutterRef.scrollTop = textareaRef.scrollTop = 0;
    } catch (error) {
      if (seq !== fileRequestSeq) return;
      setOpenFile(null);
      setDraft('');
      setFileError(errorText(error));
    } finally {
      if (seq === fileRequestSeq) setFileLoading(false);
    }
  }

  function selectFile(targetPath) {
    if (saving() || reloading()) return;
    if (targetPath === selectedPath() && !fileError()) return;
    if (dirty() && !confirm(`You have unsaved changes in ${selectedPath()}. Discard them and open ${targetPath}?`)) return;
    loadFile(targetPath, { force: true });
  }

  async function refreshAll() {
    await p.refresh('plugin-configs');
    const current = selectedPath();
    if (current && !dirty() && !saving()) {
      await loadFile(current, { force: true });
    }
  }

  function toggleDir(dirPath) {
    setCollapsed(prev => ({ ...prev, [dirPath]: !prev[dirPath] }));
  }

  const isExpanded = dirPath => !!search().trim() || !collapsed()[dirPath];

  function discardChanges() {
    if (!openFile() || saving()) return;
    setDraft(openFile().content);
    setFeedback('Unsaved changes discarded.');
    setTone('');
  }

  async function saveFile(event) {
    if (event) event.preventDefault();
    const current = openFile();
    if (!current || !dirty() || saving() || fileLoading() || overLimit()) return;
    setSaving(true);
    setFeedback(`Saving ${current.path}…`);
    setTone('wait');
    try {
      const saved = await p.api('plugin-configs/file', { path: current.path, content: draft() });
      setOpenFile(saved);
      setDraft(saved.content);
      if (!selectedPlugin() && saved.suggested_plugin) setSelectedPlugin(saved.suggested_plugin);
      setFeedback(`Saved ${saved.path}. Changes take effect on plugin reload, map change, or server restart.`);
      setTone('');
    } catch (error) {
      setFeedback(errorText(error));
      setTone('error');
    } finally {
      setSaving(false);
    }
  }

  async function resetToOverlay() {
    const current = openFile();
    if (!current || current.source !== 'panel' || !current.has_overlay || saving() || fileLoading()) return;
    if (!confirm(`Discard the panel override for ${current.path} and restore the mods overlay copy?`)) return;
    setSaving(true);
    setFeedback(`Restoring ${current.path} from overlay…`);
    setTone('wait');
    try {
      const restored = await p.api('plugin-configs/reset', { path: current.path });
      setOpenFile(restored);
      setDraft(restored.content);
      setFeedback(`Restored ${restored.path} from the mods overlay.`);
      setTone('');
      await p.refresh('plugin-configs');
    } catch (error) {
      setFeedback(errorText(error));
      setTone('error');
    } finally {
      setSaving(false);
    }
  }

  async function reloadTarget(target) {
    const current = openFile();
    if (!current || saving() || reloading() || fileLoading() || dirty() || !p.running()) return;
    if (target === 'config' && !current.can_reload_config) return;
    if (target === 'plugin' && (!current.can_reload_plugin || !selectedPlugin())) return;
    const label = target === 'config' ? `config (${current.config_reload_hint})` : `plugin ${selectedPlugin()}`;
    setReloading(true);
    setFeedback(`Reloading ${label}…`);
    setTone('wait');
    try {
      const res = await p.api('plugin-configs/reload', {
        path: current.path,
        target,
        plugin: target === 'plugin' ? selectedPlugin() : '',
      });
      setFeedback(`Sent live command: ${res.command}. Check Console for server output.`);
      setTone('');
    } catch (error) {
      setFeedback(errorText(error));
      setTone('error');
    } finally {
      setReloading(false);
    }
  }

  function handleEditorKeyDown(event) {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
      event.preventDefault();
      saveFile();
    }
  }

  function syncScroll() {
    if (gutterRef && textareaRef) {
      gutterRef.scrollTop = textareaRef.scrollTop;
    }
  }

  function DirNode(nodeProps) {
    const node = () => nodeProps.node;
    const expanded = () => isExpanded(node().path);
    const padLeft = () => `${0.6 + nodeProps.depth * 0.95}rem`;
    return (
      <div class="files-tree-group">
        <button
          type="button"
          class="files-dir-btn"
          style={{ 'padding-left': padLeft() }}
          aria-expanded={String(expanded())}
          onClick={() => toggleDir(node().path)}
        >
          <ChevronIcon />
          <FolderIcon />
          <span class="files-dir-name">{node().name}</span>
          <span class="annotation">{node().count}</span>
        </button>
        <Show when={expanded()}>
          <div class="files-tree-children">
            <For each={node().dirs}>{child => <DirNode node={child} depth={nodeProps.depth + 1} />}</For>
            <For each={node().files}>
              {file => {
                const meta = () => sourceMeta[file.source] || sourceMeta.game;
                return (
                  <button
                    type="button"
                    class="files-item-btn"
                    style={{ 'padding-left': `${1.55 + nodeProps.depth * 0.95}rem` }}
                    aria-current={selectedPath() === file.path ? 'true' : undefined}
                    onClick={() => selectFile(file.path)}
                  >
                    <FileIcon />
                    <span class="files-item-name">{file.name}</span>
                    <Show when={file.source === 'panel'}>
                      <span class="files-item-badge" data-source="panel">Panel</span>
                    </Show>
                    <span class="files-item-size annotation">{bytes(file.size)}</span>
                  </button>
                );
              }}
            </For>
          </div>
        </Show>
      </div>
    );
  }

  const currentSource = () => sourceMeta[openFile()?.source] || sourceMeta.game;

  return (
    <section id="view-files" aria-labelledby="title-files" hidden={!props.active()}>
      <header class="view-heading">
        <div>
          <h1 id="title-files">Files</h1>
          <p>Browse and edit <code>cfg/server.cfg</code> and SourceMod plugin config files under <code>cfg/sourcemod/</code> and <code>addons/sourcemod/configs/</code>.</p>
        </div>
        <button type="button" disabled={p.loading['plugin-configs'] || saving()} onClick={refreshAll}>Refresh</button>
      </header>

      <AdminMenu panel={p} />
      <AdminMenu panel={p} standalone />

      <div class="files-layout">
        <aside class="files-browser" aria-label="Config file browser">
          <div class="files-search-bar">
            <label class="visually-hidden" for="files-filter">Filter config files</label>
            <input
              id="files-filter"
              type="search"
              placeholder="Filter config files by path..."
              autocomplete="off"
              spellcheck="false"
              value={search()}
              onInput={e => setSearch(e.currentTarget.value)}
            />
          </div>
          <div class="files-scopes" role="tablist" aria-label="Config directories">
            <For each={scopes}>
              {([id, label]) => (
                <button
                  type="button"
                  role="tab"
                  class="commands-cat-pill"
                  aria-selected={String(scope() === id)}
                  onClick={() => setScope(id)}
                >
                  {label}
                </button>
              )}
            </For>
          </div>
          <div class="files-browser-meta">
            <span class="annotation">
              {p.data['plugin-configs']
                ? `${filtered().length} of ${allFiles().length} ${allFiles().length === 1 ? 'file' : 'files'}`
                : 'Loading…'}
            </span>
          </div>
          <div class="files-tree" role="region" aria-label="Config directory tree">
            <Show when={listMessage()}>
              <p class="empty" role="status" data-tone={p.errors['plugin-configs'] && !p.data['plugin-configs'] ? 'error' : ''}>
                {listMessage()}
              </p>
            </Show>
            <For each={tree()}>{root => <DirNode node={root} depth={0} />}</For>
          </div>
        </aside>

        <div class="files-editor" aria-label="Config file editor">
          <Show
            when={selectedPath()}
            fallback={
              <div class="files-empty-prompt">
                <p class="empty">Select a config file from the browser to view and edit it.</p>
                <p class="files-scope-note">
                  Only <code>cfg/server.cfg</code> and existing text configs inside <code>cfg/sourcemod/</code> and <code>addons/sourcemod/configs/</code> can be modified.
                  Edits are persisted by the panel supervisor and re-applied automatically on server restarts.
                </p>
              </div>
            }
          >
            <Show when={fileLoading()}>
              <p class="empty" role="status">Loading {selectedPath()}…</p>
            </Show>
            <Show when={!fileLoading() && fileError()}>
              <div class="files-error-box" role="alert">
                <p class="empty" data-tone="error">Could not open {selectedPath()}: {fileError()}</p>
                <button type="button" onClick={() => loadFile(selectedPath(), { force: true })}>Retry</button>
              </div>
            </Show>
            <Show when={!fileLoading() && !fileError() && openFile()}>
              {file => (
                <form class="files-editor-form" onSubmit={saveFile}>
                  <header class="files-editor-head">
                    <div class="files-editor-title">
                      <h2>{file().path}</h2>
                    </div>
                    <div class="files-badges">
                      <span class="files-badge" data-source={currentSource().tone} title={currentSource().title}>
                        {currentSource().label}
                      </span>
                      <Show when={dirty()}>
                        <span class="files-badge" data-state="dirty">Unsaved</span>
                      </Show>
                    </div>
                  </header>

                  <div class="files-editor-well" data-wrapped={String(wordWrap())}>
                    <Show when={!wordWrap()}>
                      <pre ref={gutterRef} class="files-gutter" aria-hidden="true">{lineNumbers()}</pre>
                    </Show>
                    <label class="visually-hidden" for="files-editor-textarea">Contents of {file().path}</label>
                    <textarea
                      ref={textareaRef}
                      id="files-editor-textarea"
                      class="files-textarea"
                      spellcheck="false"
                      autocomplete="off"
                      autocapitalize="off"
                      wrap={wordWrap() ? 'soft' : 'off'}
                      readOnly={saving()}
                      value={draft()}
                      onInput={e => setDraft(e.currentTarget.value)}
                      onScroll={syncScroll}
                      onKeyDown={handleEditorKeyDown}
                    />
                  </div>

                  <div class="files-editor-meta">
                    <span class="annotation" data-tone={overLimit() ? 'error' : ''}>
                      {lineCount()} {lineCount() === 1 ? 'line' : 'lines'} · {bytes(draftBytes())} / {bytes(maxBytes())} · UTF-8
                    </span>
                    <label class="console-toggle">
                      <input
                        type="checkbox"
                        checked={wordWrap()}
                        onChange={e => setWordWrap(e.currentTarget.checked)}
                      />
                      Word wrap
                    </label>
                  </div>

                  <Show when={overLimit()}>
                    <p class="feedback" role="alert" data-tone="error">
                      Content exceeds the {bytes(maxBytes())} editor limit. Reduce file size before saving.
                    </p>
                  </Show>

                  <div class="files-editor-actions">
                    <button
                      type="submit"
                      class="primary"
                      disabled={!dirty() || saving() || reloading() || fileLoading() || overLimit()}
                    >
                      {saving() ? 'Saving…' : 'Save file'}
                    </button>
                    <Show
                      when={dirty()}
                      fallback={
                        <button type="button" disabled={saving() || reloading() || fileLoading()} onClick={() => loadFile(file().path, { force: true })}>
                          Reload from disk
                        </button>
                      }
                    >
                      <button type="button" disabled={saving() || reloading()} onClick={discardChanges}>
                        Discard changes
                      </button>
                    </Show>
                    <Show when={file().source === 'panel' && file().has_overlay}>
                      <button
                        type="button"
                        class="admins-remove"
                        disabled={saving() || reloading() || fileLoading()}
                        onClick={resetToOverlay}
                      >
                        Reset to overlay
                      </button>
                    </Show>
                  </div>

                  <div class="files-reload-bar">
                    <Show
                      when={file().can_reload_config || file().can_reload_plugin}
                      fallback={
                        <p class="annotation">Core SourceMod configuration requires a server restart to take effect.</p>
                      }
                    >
                      <div class="files-reload-controls">
                        <Show when={file().can_reload_config}>
                          <button
                            type="button"
                            disabled={!p.running() || dirty() || saving() || reloading() || fileLoading()}
                            title={file().config_reload_hint}
                            onClick={() => reloadTarget('config')}
                          >
                            Reload config
                          </button>
                        </Show>
                        <Show when={file().can_reload_plugin}>
                          <div class="files-plugin-reload">
                            <label class="visually-hidden" for="files-plugin-select">Plugin to reload</label>
                            <select
                              id="files-plugin-select"
                              value={selectedPlugin()}
                              disabled={saving() || reloading() || !enabledPlugins().length}
                              onChange={e => setSelectedPlugin(e.currentTarget.value)}
                            >
                              <option value="">{enabledPlugins().length ? 'Select plugin…' : 'No plugins installed'}</option>
                              <For each={enabledPlugins()}>{name => <option value={name}>{name}</option>}</For>
                            </select>
                            <button
                              type="button"
                              disabled={!p.running() || dirty() || saving() || reloading() || fileLoading() || !selectedPlugin()}
                              onClick={() => reloadTarget('plugin')}
                            >
                              Reload plugin
                            </button>
                          </div>
                        </Show>
                      </div>
                      <p class="annotation">
                        {!p.running()
                          ? 'Start the server to reload configs or plugins live.'
                          : dirty()
                            ? 'Save changes before reloading on the live server.'
                            : file().can_reload_config && file().config_reload_hint
                              ? `Config reload runs: ${file().config_reload_hint}`
                              : 'Reloads the selected .smx plugin so it re-reads this config.'}
                      </p>
                    </Show>
                  </div>

                  <p class="feedback" role="status" data-tone={tone()}>{feedback()}</p>
                </form>
              )}
            </Show>
          </Show>
        </div>
      </div>
    </section>
  );
}
