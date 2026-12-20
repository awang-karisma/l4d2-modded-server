package panel

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
)

type adminMenuResponse struct {
	Categories []adminMenuCategory `json:"categories"`
	Revision   string              `json:"revision"`
	Starter    bool                `json:"starter"`
}

func adminMenuRevision(file pluginConfigFile) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(file.Source+"\x00"+file.Content)))
}

func (p *panel) loadAdminMenuFile(w http.ResponseWriter) (pluginConfigFile, bool) {
	if p.pluginConfigDB() == nil {
		writeError(w, http.StatusServiceUnavailable, "panel database is unavailable")
		return pluginConfigFile{}, false
	}
	// SourceMod prefers this legacy path when present, ignoring the new file.
	for _, file := range []struct{ root, path string }{
		{p.gameDir, "addons/sourcemod/configs/dynamicmenu/menu.ini"},
		{p.modsDir, "sourcemod/configs/dynamicmenu/menu.ini"},
	} {
		exists, err := existsRegularRootFile(file.root, file.path)
		if err != nil {
			writePluginConfigError(w, err, "could not check legacy admin menu config")
			return pluginConfigFile{}, false
		}
		if exists {
			writeError(w, http.StatusConflict, "SourceMod uses configs/dynamicmenu/menu.ini first. Migrate it to configs/adminmenu_custom.txt before using the builder.")
			return pluginConfigFile{}, false
		}
	}
	_, legacyOverride, err := lookupPluginConfigOverride(p.pluginConfigDB(), "addons/sourcemod/configs/dynamicmenu/menu.ini")
	if err != nil {
		writePluginConfigError(w, err, "could not check legacy admin menu override")
		return pluginConfigFile{}, false
	}
	if legacyOverride {
		writeError(w, http.StatusConflict, "Remove the panel override for configs/dynamicmenu/menu.ini before using the builder.")
		return pluginConfigFile{}, false
	}
	file, err := readPluginConfig(p.gameDir, p.modsDir, p.pluginConfigDB(), adminMenuPath)
	if err != nil && !errors.Is(err, errUnknownPluginConfig) {
		writePluginConfigError(w, err, "could not read admin menu config")
		return pluginConfigFile{}, false
	}
	return file, true
}

func readAdminMenuCategories(w http.ResponseWriter, file pluginConfigFile) ([]adminMenuCategory, bool) {
	categories, err := parseAdminMenu(file.Content)
	if err != nil {
		writeError(w, http.StatusConflict, "Cannot open this config in the builder: "+err.Error()+". Edit adminmenu_custom.txt in Files instead.")
		return nil, false
	}
	return categories, true
}

func (p *panel) adminMenuGet(w http.ResponseWriter, r *http.Request) {
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	file, ok := p.loadAdminMenuFile(w)
	if !ok {
		return
	}
	categories, ok := readAdminMenuCategories(w, file)
	if !ok {
		return
	}
	starter := len(categories) == 0 && file.Source != "panel"
	if starter {
		categories = defaultAdminMenu()
	}
	writeJSON(w, http.StatusOK, adminMenuResponse{categories, adminMenuRevision(file), starter})
}

func (p *panel) adminMenuSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Categories []adminMenuCategory `json:"categories"`
		Revision   string              `json:"revision"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Categories == nil || body.Revision == "" {
		writeError(w, http.StatusBadRequest, "categories and revision are required")
		return
	}
	content, err := renderAdminMenu(body.Categories)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	file, ok := p.loadAdminMenuFile(w)
	if !ok {
		return
	}
	if _, ok := readAdminMenuCategories(w, file); !ok {
		return
	}
	if body.Revision != adminMenuRevision(file) {
		writeError(w, http.StatusConflict, "The menu file changed. Reload the builder before saving again.")
		return
	}
	file, err = savePluginConfig(p.gameDir, p.modsDir, p.pluginConfigDB(), adminMenuPath, content, true)
	if err != nil {
		writePluginConfigError(w, err, "could not save admin menu config")
		return
	}
	writeJSON(w, http.StatusOK, adminMenuResponse{body.Categories, adminMenuRevision(file), false})
}
