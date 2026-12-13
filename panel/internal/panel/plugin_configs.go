package panel

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxPluginConfigBytes = 512 << 10

type pluginConfigScope struct {
	id      string
	modsSub string
	gameSub string
}

var pluginConfigScopes = []pluginConfigScope{
	{id: "cfg/sourcemod", modsSub: "cfg/sourcemod", gameSub: "cfg/sourcemod"},
	{id: "addons/sourcemod/configs", modsSub: "sourcemod/configs", gameSub: "addons/sourcemod/configs"},
	{id: "cfg", modsSub: "cfg", gameSub: "cfg"},
}

var allowedPluginConfigExts = map[string]bool{
	".cfg":  true,
	".ini":  true,
	".txt":  true,
	".kv":   true,
	".vdf":  true,
	".json": true,
	".toml": true,
	".yaml": true,
	".yml":  true,
}

var (
	errInvalidPluginConfigPath = errors.New("path must reference an allowed text config file under cfg/sourcemod/ or addons/sourcemod/configs/")
	errUnknownPluginConfig     = errors.New("plugin config file not found")
	errPluginConfigTooLarge    = errors.New("plugin config file exceeds the 512 KiB editor limit")
	errPluginConfigNotText     = errors.New("plugin config file must be valid UTF-8 text without null bytes")
	errPluginConfigNoOverlay   = errors.New("no overlay file exists in mods to restore")
	errReloadUnsupported       = errors.New("this config type does not support direct config reload")
	errInvalidReloadTarget     = errors.New("reload target must be config or plugin")
	errUnknownReloadPlugin     = errors.New("selected plugin is not installed or enabled")
)

type pluginConfigOverride struct {
	Path      string
	Content   string
	UpdatedAt int64
}

type pluginConfigEntry struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Dir        string `json:"dir"`
	Scope      string `json:"scope"`
	Size       int64  `json:"size"`
	ModifiedAt int64  `json:"modified_at"`
	Source     string `json:"source"`
	HasOverlay bool   `json:"has_overlay"`
	HasGame    bool   `json:"has_game"`
	Editable   bool   `json:"editable"`
}

type pluginConfigFile struct {
	Path             string `json:"path"`
	Name             string `json:"name"`
	Dir              string `json:"dir"`
	Scope            string `json:"scope"`
	Content          string `json:"content"`
	Size             int64  `json:"size"`
	ModifiedAt       int64  `json:"modified_at"`
	Source           string `json:"source"`
	HasOverlay       bool   `json:"has_overlay"`
	HasGame          bool   `json:"has_game"`
	CanReloadConfig  bool   `json:"can_reload_config"`
	ConfigReloadHint string `json:"config_reload_hint,omitempty"`
	CanReloadPlugin  bool   `json:"can_reload_plugin"`
	SuggestedPlugin  string `json:"suggested_plugin,omitempty"`
}

func isSourceModAdminConfig(rel string) bool {
	switch strings.ToLower(rel) {
	case "admins.cfg", "admin_groups.cfg", "admin_overrides.cfg", "admin_levels.cfg":
		return true
	default:
		return false
	}
}

func formatExecConfigCmd(rel string) (string, bool) {
	if strings.ContainsAny(rel, "\"';\r\n\x00") {
		return "", false
	}
	target := "sourcemod/" + rel
	if strings.IndexFunc(target, unicode.IsSpace) >= 0 {
		return fmt.Sprintf(`exec "%s"`, target), true
	}
	return "exec " + target, true
}

func listEnabledSMXPlugins(gameDir, modsDir string) ([]string, error) {
	mods, err := listMods(gameDir, modsDir, []modSpec{modSpecs[1]})
	if err != nil {
		return nil, err
	}
	plugins := make([]string, 0, len(mods))
	for _, item := range mods {
		if item.Enabled && item.Name != "l4d2_panel_bridge.smx" {
			plugins = append(plugins, item.Name)
		}
	}
	return plugins, nil
}

func matchPluginForConfig(rel string, enabledPlugins []string) string {
	if len(enabledPlugins) == 0 {
		return ""
	}
	base := path.Base(rel)
	stem := strings.TrimSuffix(base, path.Ext(base))
	candidates := []string{stem}
	if dir, _, hasSub := strings.Cut(rel, "/"); hasSub && dir != "" && !strings.EqualFold(dir, stem) {
		candidates = append(candidates, dir)
	}
	for _, cand := range candidates {
		want := cand + ".smx"
		for _, plugin := range enabledPlugins {
			if strings.EqualFold(plugin, want) {
				return plugin
			}
		}
	}
	return ""
}

func classifyPluginConfigReload(scope pluginConfigScope, rel string, enabledPlugins []string) (canReloadConfig bool, configCmd string, canReloadPlugin bool, suggestedPlugin string) {
	if scope.id == "cfg" {
		return true, "exec server.cfg", false, ""
	}
	if scope.id == "cfg/sourcemod" {
		if strings.EqualFold(path.Ext(rel), ".cfg") {
			if cmd, ok := formatExecConfigCmd(rel); ok {
				canReloadConfig = true
				configCmd = cmd
			}
		}
		canReloadPlugin = true
		suggestedPlugin = matchPluginForConfig(rel, enabledPlugins)
		return
	}
	if isSourceModAdminConfig(rel) {
		return true, "sm_reloadadmins", false, ""
	}
	if strings.EqualFold(rel, "core.cfg") {
		return false, "", false, ""
	}
	return false, "", true, matchPluginForConfig(rel, enabledPlugins)
}

func formatReloadPluginCmd(pluginName string) (string, error) {
	if !validModName(pluginName, ".smx") || strings.ContainsAny(pluginName, "\"';\r\n\x00") {
		return "", errUnknownReloadPlugin
	}
	if strings.IndexFunc(pluginName, unicode.IsSpace) >= 0 {
		return fmt.Sprintf(`sm plugins reload "%s"`, pluginName), nil
	}
	return "sm plugins reload " + pluginName, nil
}

func parsePluginConfigPath(raw string) (pluginConfigScope, string, string, bool) {
	if raw == "" || len(raw) > 512 || !utf8.ValidString(raw) {
		return pluginConfigScope{}, "", "", false
	}
	if strings.ContainsAny(raw, "\\\x00") || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return pluginConfigScope{}, "", "", false
	}
	if strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.Contains(raw, "//") {
		return pluginConfigScope{}, "", "", false
	}
	parts := strings.Split(raw, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return pluginConfigScope{}, "", "", false
		}
	}
	for _, scope := range pluginConfigScopes {
		prefix := scope.gameSub + "/"
		if rel, ok := strings.CutPrefix(raw, prefix); ok && rel != "" {
			if scope.id == "cfg" && rel != "server.cfg" {
				return pluginConfigScope{}, "", "", false
			}
			base := path.Base(rel)
			if strings.EqualFold(base, "README.md") {
				return pluginConfigScope{}, "", "", false
			}
			if scope.id == "addons/sourcemod/configs" && strings.EqualFold(rel, "admins_simple.ini") {
				return pluginConfigScope{}, "", "", false
			}
			ext := strings.ToLower(path.Ext(base))
			if !allowedPluginConfigExts[ext] || len(base) <= len(ext) {
				return pluginConfigScope{}, "", "", false
			}
			return scope, rel, prefix + rel, true
		}
	}
	return pluginConfigScope{}, "", "", false
}

func listPluginConfigOverrides(db *sql.DB) ([]pluginConfigOverride, error) {
	if db == nil {
		return nil, nil
	}
	rows, err := db.Query(`SELECT path, content, updated_at FROM plugin_configs ORDER BY path ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var overrides []pluginConfigOverride
	for rows.Next() {
		var item pluginConfigOverride
		if err := rows.Scan(&item.Path, &item.Content, &item.UpdatedAt); err != nil {
			return nil, err
		}
		overrides = append(overrides, item)
	}
	return overrides, rows.Err()
}

func lookupPluginConfigOverride(db *sql.DB, canonical string) (pluginConfigOverride, bool, error) {
	if db == nil {
		return pluginConfigOverride{}, false, nil
	}
	var item pluginConfigOverride
	err := db.QueryRow(`SELECT path, content, updated_at FROM plugin_configs WHERE path = ?`, canonical).Scan(&item.Path, &item.Content, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return pluginConfigOverride{}, false, nil
	}
	if err != nil {
		return pluginConfigOverride{}, false, err
	}
	return item, true, nil
}

type scannedConfigMeta struct {
	size       int64
	modifiedAt int64
}

func scanPluginConfigRoot(baseDir string, useMods bool) (map[string]scannedConfigMeta, error) {
	found := make(map[string]scannedConfigMeta)
	if baseDir == "" {
		return found, nil
	}
	root, err := optionalRoot(baseDir)
	if errors.Is(err, fs.ErrNotExist) || root == nil {
		return found, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()

	for _, scope := range pluginConfigScopes {
		sub := scope.gameSub
		if useMods {
			sub = scope.modsSub
		}
		if scope.id == "cfg" {
			name := sub + "/server.cfg"
			info, err := root.Lstat(name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if info.Mode().IsRegular() {
				found["cfg/server.cfg"] = scannedConfigMeta{size: info.Size(), modifiedAt: info.ModTime().Unix()}
			}
			continue
		}
		exists, err := optionalDir(root, sub)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		walkErr := fs.WalkDir(root.FS(), sub, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if name == sub {
				return nil
			}
			base := entry.Name()
			if strings.HasPrefix(base, ".") {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			rel := strings.TrimPrefix(filepath.ToSlash(name), sub+"/")
			canonical := scope.gameSub + "/" + rel
			if _, _, _, ok := parsePluginConfigPath(canonical); !ok {
				return nil
			}
			info, err := root.Lstat(name)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			found[canonical] = scannedConfigMeta{
				size:       info.Size(),
				modifiedAt: info.ModTime().Unix(),
			}
			return nil
		})
		if walkErr != nil {
			return nil, walkErr
		}
	}
	return found, nil
}

func listPluginConfigs(gameDir, modsDir string, db *sql.DB) ([]pluginConfigEntry, error) {
	overlayFiles, err := scanPluginConfigRoot(modsDir, true)
	if err != nil {
		return nil, err
	}
	gameFiles, err := scanPluginConfigRoot(gameDir, false)
	if err != nil {
		return nil, err
	}
	overrides, err := listPluginConfigOverrides(db)
	if err != nil {
		return nil, err
	}
	overrideMap := make(map[string]pluginConfigOverride, len(overrides))
	for _, item := range overrides {
		if _, _, canonical, ok := parsePluginConfigPath(item.Path); ok {
			overrideMap[canonical] = item
		}
	}

	paths := make(map[string]struct{}, len(overlayFiles)+len(gameFiles)+len(overrideMap))
	for p := range overlayFiles {
		paths[p] = struct{}{}
	}
	for p := range gameFiles {
		paths[p] = struct{}{}
	}
	for p := range overrideMap {
		paths[p] = struct{}{}
	}

	entries := make([]pluginConfigEntry, 0, len(paths))
	for canonical := range paths {
		scope, _, _, ok := parsePluginConfigPath(canonical)
		if !ok {
			continue
		}
		_, hasOverlay := overlayFiles[canonical]
		_, hasGame := gameFiles[canonical]
		var size int64
		var modifiedAt int64
		var source string
		if ov, ok := overrideMap[canonical]; ok {
			source = "panel"
			size = int64(len(ov.Content))
			modifiedAt = ov.UpdatedAt
		} else if meta, ok := overlayFiles[canonical]; ok {
			source = "overlay"
			size = meta.size
			modifiedAt = meta.modifiedAt
		} else {
			meta := gameFiles[canonical]
			source = "game"
			size = meta.size
			modifiedAt = meta.modifiedAt
		}
		entries = append(entries, pluginConfigEntry{
			Path:       canonical,
			Name:       path.Base(canonical),
			Dir:        path.Dir(canonical),
			Scope:      scope.id,
			Size:       size,
			ModifiedAt: modifiedAt,
			Source:     source,
			HasOverlay: hasOverlay,
			HasGame:    hasGame,
			Editable:   size <= maxPluginConfigBytes,
		})
	}

	slices.SortFunc(entries, func(a, b pluginConfigEntry) int {
		return strings.Compare(a.Path, b.Path)
	})
	return entries, nil
}

func readRegularRootFile(baseDir, relPath string) (content string, modTime int64, exists bool, err error) {
	if baseDir == "" {
		return "", 0, false, nil
	}
	root, err := optionalRoot(baseDir)
	if err != nil || root == nil {
		return "", 0, false, err
	}
	defer root.Close()
	info, err := root.Lstat(filepath.FromSlash(relPath))
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, false, errInvalidPluginConfigPath
	}
	if info.Size() > maxPluginConfigBytes {
		return "", info.ModTime().Unix(), true, errPluginConfigTooLarge
	}
	raw, err := root.ReadFile(filepath.FromSlash(relPath))
	if err != nil {
		return "", 0, false, err
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", 0, true, errPluginConfigNotText
	}
	return string(raw), info.ModTime().Unix(), true, nil
}

func existsRegularRootFile(baseDir, relPath string) (bool, error) {
	if baseDir == "" {
		return false, nil
	}
	root, err := optionalRoot(baseDir)
	if err != nil || root == nil {
		return false, err
	}
	defer root.Close()
	info, err := root.Lstat(filepath.FromSlash(relPath))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errInvalidPluginConfigPath
	}
	return true, nil
}

func readPluginConfig(gameDir, modsDir string, db *sql.DB, rawPath string) (pluginConfigFile, error) {
	scope, rel, canonical, ok := parsePluginConfigPath(rawPath)
	if !ok {
		return pluginConfigFile{}, errInvalidPluginConfigPath
	}
	modsRel := scope.modsSub + "/" + rel
	gameRel := scope.gameSub + "/" + rel

	hasOverlay, err := existsRegularRootFile(modsDir, modsRel)
	if err != nil {
		return pluginConfigFile{}, err
	}
	hasGame, err := existsRegularRootFile(gameDir, gameRel)
	if err != nil {
		return pluginConfigFile{}, err
	}

	ov, hasOverride, err := lookupPluginConfigOverride(db, canonical)
	if err != nil {
		return pluginConfigFile{}, err
	}

	var content string
	var modifiedAt int64
	var source string
	switch {
	case hasOverride:
		if len(ov.Content) > maxPluginConfigBytes {
			return pluginConfigFile{}, errPluginConfigTooLarge
		}
		if !utf8.ValidString(ov.Content) || strings.ContainsRune(ov.Content, 0) {
			return pluginConfigFile{}, errPluginConfigNotText
		}
		content = ov.Content
		modifiedAt = ov.UpdatedAt
		source = "panel"
	case hasOverlay:
		content, modifiedAt, _, err = readRegularRootFile(modsDir, modsRel)
		if err != nil {
			return pluginConfigFile{}, err
		}
		source = "overlay"
	case hasGame:
		content, modifiedAt, _, err = readRegularRootFile(gameDir, gameRel)
		if err != nil {
			return pluginConfigFile{}, err
		}
		source = "game"
	default:
		return pluginConfigFile{}, errUnknownPluginConfig
	}

	enabledPlugins, err := listEnabledSMXPlugins(gameDir, modsDir)
	if err != nil {
		return pluginConfigFile{}, err
	}
	canReloadCfg, cfgHint, canReloadPlg, suggested := classifyPluginConfigReload(scope, rel, enabledPlugins)
	return pluginConfigFile{
		Path:             canonical,
		Name:             path.Base(canonical),
		Dir:              path.Dir(canonical),
		Scope:            scope.id,
		Content:          content,
		Size:             int64(len(content)),
		ModifiedAt:       modifiedAt,
		Source:           source,
		HasOverlay:       hasOverlay,
		HasGame:          hasGame,
		CanReloadConfig:  canReloadCfg,
		ConfigReloadHint: cfgHint,
		CanReloadPlugin:  canReloadPlg,
		SuggestedPlugin:  suggested,
	}, nil
}

func writePluginConfigToGameDir(gameDir string, scope pluginConfigScope, canonical, content string) (bool, error) {
	if gameDir == "" {
		return false, nil
	}
	game, err := optionalRoot(gameDir)
	if err != nil || game == nil {
		return false, err
	}
	defer game.Close()

	if scope.id == "addons/sourcemod/configs" {
		hasSM, err := optionalDir(game, "addons/sourcemod")
		if err != nil || !hasSM {
			return false, err
		}
	}
	if err := replaceGameFile(game, filepath.FromSlash(canonical), 0644, strings.NewReader(content)); err != nil {
		return false, err
	}
	return true, nil
}

func savePluginConfig(gameDir, modsDir string, db *sql.DB, rawPath, content string) (pluginConfigFile, error) {
	scope, rel, canonical, ok := parsePluginConfigPath(rawPath)
	if !ok {
		return pluginConfigFile{}, errInvalidPluginConfigPath
	}
	if len(content) > maxPluginConfigBytes {
		return pluginConfigFile{}, errPluginConfigTooLarge
	}
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return pluginConfigFile{}, errPluginConfigNotText
	}
	modsRel := scope.modsSub + "/" + rel
	gameRel := scope.gameSub + "/" + rel

	hasOverlay, err := existsRegularRootFile(modsDir, modsRel)
	if err != nil {
		return pluginConfigFile{}, err
	}
	hasGame, err := existsRegularRootFile(gameDir, gameRel)
	if err != nil {
		return pluginConfigFile{}, err
	}
	_, hasOverride, err := lookupPluginConfigOverride(db, canonical)
	if err != nil {
		return pluginConfigFile{}, err
	}
	if !hasOverlay && !hasGame && !hasOverride {
		return pluginConfigFile{}, errUnknownPluginConfig
	}

	now := time.Now().Unix()
	if db != nil {
		if _, err := db.Exec(`INSERT INTO plugin_configs(path, content, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(path) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`, canonical, content, now); err != nil {
			return pluginConfigFile{}, err
		}
	}
	wroteGame, err := writePluginConfigToGameDir(gameDir, scope, canonical, content)
	if err != nil {
		return pluginConfigFile{}, err
	}
	hasGame = hasGame || wroteGame
	source := "panel"
	if db == nil {
		source = "game"
	}
	enabledPlugins, err := listEnabledSMXPlugins(gameDir, modsDir)
	if err != nil {
		return pluginConfigFile{}, err
	}
	canReloadCfg, cfgHint, canReloadPlg, suggested := classifyPluginConfigReload(scope, rel, enabledPlugins)
	return pluginConfigFile{
		Path:             canonical,
		Name:             path.Base(canonical),
		Dir:              path.Dir(canonical),
		Scope:            scope.id,
		Content:          content,
		Size:             int64(len(content)),
		ModifiedAt:       now,
		Source:           source,
		HasOverlay:       hasOverlay,
		HasGame:          hasGame,
		CanReloadConfig:  canReloadCfg,
		ConfigReloadHint: cfgHint,
		CanReloadPlugin:  canReloadPlg,
		SuggestedPlugin:  suggested,
	}, nil
}

func resetPluginConfig(gameDir, modsDir string, db *sql.DB, rawPath string) (pluginConfigFile, error) {
	scope, rel, canonical, ok := parsePluginConfigPath(rawPath)
	if !ok {
		return pluginConfigFile{}, errInvalidPluginConfigPath
	}
	modsRel := scope.modsSub + "/" + rel
	content, modifiedAt, exists, err := readRegularRootFile(modsDir, modsRel)
	if err != nil {
		return pluginConfigFile{}, err
	}
	if !exists {
		return pluginConfigFile{}, errPluginConfigNoOverlay
	}
	if db != nil {
		if _, err := db.Exec(`DELETE FROM plugin_configs WHERE path = ?`, canonical); err != nil {
			return pluginConfigFile{}, err
		}
	}
	wroteGame, err := writePluginConfigToGameDir(gameDir, scope, canonical, content)
	if err != nil {
		return pluginConfigFile{}, err
	}
	hasGame, err := existsRegularRootFile(gameDir, scope.gameSub+"/"+rel)
	if err != nil {
		return pluginConfigFile{}, err
	}
	enabledPlugins, err := listEnabledSMXPlugins(gameDir, modsDir)
	if err != nil {
		return pluginConfigFile{}, err
	}
	canReloadCfg, cfgHint, canReloadPlg, suggested := classifyPluginConfigReload(scope, rel, enabledPlugins)
	return pluginConfigFile{
		Path:             canonical,
		Name:             path.Base(canonical),
		Dir:              path.Dir(canonical),
		Scope:            scope.id,
		Content:          content,
		Size:             int64(len(content)),
		ModifiedAt:       modifiedAt,
		Source:           "overlay",
		HasOverlay:       true,
		HasGame:          hasGame || wroteGame,
		CanReloadConfig:  canReloadCfg,
		ConfigReloadHint: cfgHint,
		CanReloadPlugin:  canReloadPlg,
		SuggestedPlugin:  suggested,
	}, nil
}

func syncPluginConfigs(game *os.Root, hasFramework bool, overrides []pluginConfigOverride) error {
	for _, item := range overrides {
		scope, _, canonical, ok := parsePluginConfigPath(item.Path)
		if !ok {
			continue
		}
		if scope.id == "addons/sourcemod/configs" && !hasFramework {
			continue
		}
		if len(item.Content) > maxPluginConfigBytes || !utf8.ValidString(item.Content) || strings.ContainsRune(item.Content, 0) {
			return fmt.Errorf("invalid stored plugin config %s", canonical)
		}
		if err := replaceGameFile(game, filepath.FromSlash(canonical), 0644, strings.NewReader(item.Content)); err != nil {
			return err
		}
	}
	return nil
}

func (p *panel) pluginConfigDB() *sql.DB {
	if p.stats == nil {
		return nil
	}
	return p.stats.db
}

func (p *panel) pluginConfigsList(w http.ResponseWriter, r *http.Request) {
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	files, err := listPluginConfigs(p.gameDir, p.modsDir, p.pluginConfigDB())
	if err != nil {
		log.Printf("plugin config scan: %v", err)
		writeError(w, http.StatusInternalServerError, "could not read plugin config files")
		return
	}
	plugins, err := listEnabledSMXPlugins(p.gameDir, p.modsDir)
	if err != nil {
		log.Printf("plugin scan: %v", err)
		writeError(w, http.StatusInternalServerError, "could not read installed plugins")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Files   []pluginConfigEntry `json:"files"`
		Plugins []string            `json:"plugins"`
		Limit   int                 `json:"max_bytes"`
	}{Files: files, Plugins: plugins, Limit: maxPluginConfigBytes})
}

func writePluginConfigError(w http.ResponseWriter, err error, fallback string) {
	switch {
	case errors.Is(err, errInvalidPluginConfigPath), errors.Is(err, errPluginConfigNotText),
		errors.Is(err, errReloadUnsupported), errors.Is(err, errInvalidReloadTarget), errors.Is(err, errUnknownReloadPlugin):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, errUnknownPluginConfig), errors.Is(err, errPluginConfigNoOverlay):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errPluginConfigTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
	default:
		log.Printf("plugin config: %v", err)
		writeError(w, http.StatusInternalServerError, fallback)
	}
}

func (p *panel) pluginConfigRead(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.Query().Get("path")
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	file, err := readPluginConfig(p.gameDir, p.modsDir, p.pluginConfigDB(), rawPath)
	if err != nil {
		writePluginConfigError(w, err, "could not read plugin config file")
		return
	}
	writeJSON(w, http.StatusOK, file)
}

func (p *panel) pluginConfigSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path    string  `json:"path"`
		Content *string `json:"content"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, errPluginConfigTooLarge.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if body.Content == nil {
		writeError(w, http.StatusBadRequest, "content is required")
		return
	}
	if p.pluginConfigDB() == nil {
		writeError(w, http.StatusServiceUnavailable, "panel database is unavailable")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	file, err := savePluginConfig(p.gameDir, p.modsDir, p.pluginConfigDB(), body.Path, *body.Content)
	if err != nil {
		writePluginConfigError(w, err, "could not save plugin config file")
		return
	}
	writeJSON(w, http.StatusOK, file)
}

func (p *panel) pluginConfigReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if p.pluginConfigDB() == nil {
		writeError(w, http.StatusServiceUnavailable, "panel database is unavailable")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	file, err := resetPluginConfig(p.gameDir, p.modsDir, p.pluginConfigDB(), body.Path)
	if err != nil {
		writePluginConfigError(w, err, "could not reset plugin config file")
		return
	}
	writeJSON(w, http.StatusOK, file)
}

func (p *panel) pluginConfigReload(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path   string `json:"path"`
		Target string `json:"target"`
		Plugin string `json:"plugin"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Target != "config" && body.Target != "plugin" {
		writePluginConfigError(w, errInvalidReloadTarget, "invalid reload target")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	file, err := readPluginConfig(p.gameDir, p.modsDir, p.pluginConfigDB(), body.Path)
	var plugins []string
	if err == nil && body.Target == "plugin" {
		plugins, err = listEnabledSMXPlugins(p.gameDir, p.modsDir)
	}
	p.release()
	if err != nil {
		writePluginConfigError(w, err, "could not prepare reload")
		return
	}
	var cmd string
	switch body.Target {
	case "config":
		if !file.CanReloadConfig || file.ConfigReloadHint == "" {
			writePluginConfigError(w, errReloadUnsupported, "config reload unsupported")
			return
		}
		cmd = file.ConfigReloadHint
	case "plugin":
		if !file.CanReloadPlugin {
			writePluginConfigError(w, errReloadUnsupported, "plugin reload unsupported")
			return
		}
		if !slices.Contains(plugins, body.Plugin) {
			writePluginConfigError(w, errUnknownReloadPlugin, "unknown plugin")
			return
		}
		cmd, err = formatReloadPluginCmd(body.Plugin)
		if err != nil {
			writePluginConfigError(w, err, "invalid plugin name")
			return
		}
	}
	if err := p.game.consoleCommand(cmd); errors.Is(err, errNotRunning) || errors.Is(err, errCommandBusy) {
		writeError(w, http.StatusConflict, err.Error())
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Command string `json:"command"`
	}{Command: cmd})
}
