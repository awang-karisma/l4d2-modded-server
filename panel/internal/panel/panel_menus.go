package panel

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

const panelMenusDir = "addons/sourcemod/configs/panel_menus/"

var (
	panelMenuID      = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	panelMenuCommand = regexp.MustCompile(`^sm_[a-z0-9_]{1,28}$`)
)

type panelMenuSummary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Command string `json:"command"`
	Enabled bool   `json:"enabled"`
	Error   string `json:"error,omitempty"`
}

type panelMenuFile struct {
	panelMenuSummary
	Admin      string              `json:"admin"`
	Direct     bool                `json:"direct"`
	Categories []adminMenuCategory `json:"categories"`
	Revision   string              `json:"revision"`
	Exists     bool                `json:"exists"`
}

func panelMenuPath(id string) string { return panelMenusDir + id + ".txt" }

func parsePanelMenu(id, content string) (panelMenuFile, error) {
	menu := panelMenuFile{panelMenuSummary: panelMenuSummary{ID: id, Enabled: true}, Exists: true}
	root, err := parseMenuRoot(content, "Menu", false)
	if err != nil {
		return menu, err
	}
	values, sections, err := splitMenuFields(root)
	if err != nil {
		return menu, err
	}
	menu.Title, menu.Command, menu.Admin = takeMenuField(values, "title"), takeMenuField(values, "command"), takeMenuField(values, "admin")
	switch takeMenuField(values, "enabled") {
	case "", "1":
	case "0":
		menu.Enabled = false
	default:
		return menu, fmt.Errorf("enabled must be 0 or 1")
	}
	switch takeMenuField(values, "direct") {
	case "", "0":
	case "1":
		menu.Direct = true
	default:
		return menu, fmt.Errorf("direct must be 0 or 1")
	}
	entries, ok := sections["commands"]
	if !ok || len(sections) != 1 || len(values) != 0 {
		return menu, fmt.Errorf("unsupported fields or missing Commands section")
	}
	menu.Categories, err = parseMenuCategories(entries, true)
	return menu, err
}

func renderPanelMenu(menu panelMenuFile) (string, error) {
	if !panelMenuID.MatchString(menu.ID) {
		return "", fmt.Errorf("use a menu ID beginning with a lowercase letter, followed by up to 31 lowercase letters, numbers, underscores or hyphens")
	}
	if strings.TrimSpace(menu.Title) == "" || !menuText(menu.Title, 63) {
		return "", fmt.Errorf("enter a menu title up to 63 bytes")
	}
	if menu.Command != "" && !panelMenuCommand.MatchString(menu.Command) {
		return "", fmt.Errorf("use a lowercase sm_ opening command up to 31 bytes, or leave it blank for a submenu")
	}
	if !menuAccess(menu.Admin) {
		return "", fmt.Errorf("enter a valid menu access command or leave it blank for public access")
	}
	if len(menu.Categories) == 0 {
		return "", fmt.Errorf("add at least one menu category")
	}
	if menu.Direct && (len(menu.Categories) != 1 || len(menu.Categories[0].Items) != 1 ||
		menu.Categories[0].Items[0].Menu != "" || len(menu.Categories[0].Items[0].Steps) != 1) {
		return "", fmt.Errorf("direct picker layout requires one category, one command entry, and one argument picker")
	}
	return renderMenuCategories(menu.Categories, &menu)
}

func (p *panel) readPanelMenu(id string) (panelMenuFile, error) {
	file, err := readPluginConfig(p.gameDir, p.modsDir, p.pluginConfigDB(), panelMenuPath(id))
	if errors.Is(err, errUnknownPluginConfig) {
		return panelMenuFile{panelMenuSummary: panelMenuSummary{ID: id, Enabled: true}, Admin: "sm_admin", Categories: []adminMenuCategory{}, Revision: adminMenuRevision(file)}, nil
	}
	if err != nil {
		return panelMenuFile{}, err
	}
	menu, err := parsePanelMenu(id, file.Content)
	if err != nil {
		return menu, fmt.Errorf("%s: %w", id, err)
	}
	menu.Revision = adminMenuRevision(file)
	return menu, nil
}

func (p *panel) panelMenuList() ([]panelMenuSummary, error) {
	files, err := listPluginConfigs(p.gameDir, p.modsDir, p.pluginConfigDB())
	if err != nil {
		return nil, err
	}
	menus := []panelMenuSummary{}
	for _, file := range files {
		path, ok := strings.CutPrefix(file.Path, panelMenusDir)
		id, txt := strings.CutSuffix(path, ".txt")
		if !ok || !txt || !panelMenuID.MatchString(id) {
			continue
		}
		menu, err := p.readPanelMenu(id)
		summary := menu.panelMenuSummary
		if err != nil {
			summary.ID = id
			summary.Error = "Open the KeyValues file in Files to correct its format."
		}
		menus = append(menus, summary)
	}
	return menus, nil
}

func (p *panel) panelMenusList(w http.ResponseWriter, r *http.Request) {
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	menus, err := p.panelMenuList()
	if err != nil {
		writePluginConfigError(w, err, "could not list menu files")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Menus []panelMenuSummary `json:"menus"`
	}{menus})
}

func (p *panel) panelMenuGet(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !panelMenuID.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid menu ID")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	menu, err := p.readPanelMenu(id)
	if err != nil {
		writeError(w, http.StatusConflict, "Cannot open this menu in the builder: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, menu)
}

func (p *panel) panelMenuSave(w http.ResponseWriter, r *http.Request) {
	var menu panelMenuFile
	if !decodeBody(w, r, &menu) {
		return
	}
	content, err := renderPanelMenu(menu)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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
	current, err := p.readPanelMenu(menu.ID)
	if err != nil {
		writeError(w, http.StatusConflict, "Cannot open this menu in the builder: "+err.Error())
		return
	}
	if menu.Revision != current.Revision {
		writeError(w, http.StatusConflict, "The menu file changed. Reload it before saving again.")
		return
	}
	menus, err := p.panelMenuList()
	if err != nil {
		writePluginConfigError(w, err, "could not check existing menus")
		return
	}
	ids := make(map[string]bool, len(menus))
	for _, other := range menus {
		ids[other.ID] = true
		if menu.Enabled && menu.Command != "" && other.ID != menu.ID && other.Enabled && menu.Command == other.Command {
			writeError(w, http.StatusConflict, "The opening command is already used by menu "+other.ID)
			return
		}
	}
	for _, category := range menu.Categories {
		for _, item := range category.Items {
			if item.Menu != "" && !ids[item.Menu] {
				writeError(w, http.StatusBadRequest, "Submenu "+item.Menu+" does not exist")
				return
			}
		}
	}
	file, err := savePluginConfig(p.gameDir, p.modsDir, p.pluginConfigDB(), panelMenuPath(menu.ID), content, true)
	if err != nil {
		writePluginConfigError(w, err, "could not save menu file")
		return
	}
	menu.Revision, menu.Exists, menu.Error = adminMenuRevision(file), true, ""
	writeJSON(w, http.StatusOK, menu)
}
