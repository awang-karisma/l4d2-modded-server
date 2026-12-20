package panel

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPanelMenuDefaultConfig(t *testing.T) {
	raw, err := os.ReadFile("../../../mods/sourcemod/configs/panel_menus/rescue.txt")
	if err != nil {
		t.Fatal(err)
	}
	menu, err := parsePanelMenu("rescue", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	item := menu.Categories[0].Items[0]
	step := item.Steps[0]
	if menu.Command != "sm_rescue" || !menu.Enabled || !menu.Direct || menu.Admin != "sm_admin" || item.Command != "sm_respawn #1" || item.Execute != "player" || step.Method != "userid" || step.State != "dead" || step.Team != "survivor" {
		t.Fatalf("wrong bundled menu: %+v, action %+v", menu, item)
	}
	text, err := renderPanelMenu(menu)
	if err != nil {
		t.Fatal(err)
	}
	again, err := parsePanelMenu(menu.ID, text)
	if err != nil || !reflect.DeepEqual(menu, again) {
		t.Fatalf("menu changed on round trip: %+v %v", again, err)
	}
	if _, err := renderAdminMenu(menu.Categories); err == nil {
		t.Fatal("native admin menu silently accepted standalone player filters")
	}
}

func TestPanelMenuFiles(t *testing.T) {
	root := t.TempDir()
	stats, err := openStats(filepath.Join(root, "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	gameDir := filepath.Join(root, "game")
	file(t, filepath.Join(gameDir, "addons/sourcemod/plugins/l4d2_panel_menus.smx"), nil, 0644)
	p := &panel{stats: stats, gameDir: gameDir, modsDir: filepath.Join(root, "mods"), operation: make(chan struct{}, 1), ctx: t.Context(), game: &supervisor{state: "stopped"}}
	handler := p.handler(newBasicAuth("secret"))
	request := func(method, path string, body any, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	const endpoint = "/api/panel-menus/file"
	get := func(id string) panelMenuFile {
		t.Helper()
		var result panelMenuFile
		if err := json.Unmarshal(request(http.MethodGet, endpoint+"?id="+id, nil, 200), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	request(http.MethodGet, endpoint+"?id=..%2Fescape", nil, 400)
	a := get("rescue")
	if a.Exists || !a.Enabled || a.Admin != "sm_admin" || a.Revision == "" {
		t.Fatalf("unexpected new draft: %+v", a)
	}
	a.Title, a.Command = "Rescue", "sm_rescue"
	a.Categories = defaultAdminMenu()
	a.Direct = true
	request(http.MethodPost, endpoint, a, 200)
	request(http.MethodPost, endpoint, a, 409)
	if !get("rescue").Direct {
		t.Fatal("direct layout was not persisted")
	}
	a = get("rescue")
	a.Categories[0].Items[0].Steps = append(a.Categories[0].Items[0].Steps, adminMenuStep{Type: "onoff"})
	a.Categories[0].Items[0].Command += " @2"
	request(http.MethodPost, endpoint, a, 400)
	b := get("community")
	b.Title, b.Command, b.Admin = "Community", "sm_rescue", ""
	b.Categories = []adminMenuCategory{{Name: "Tools", Items: []adminMenuItem{{Name: "Rescue options", Menu: "rescue"}}}}
	request(http.MethodPost, endpoint, b, 409)
	b.Command = "sm_community"
	b.Categories[0].Items[0].Menu = "missing"
	request(http.MethodPost, endpoint, b, 400)
	b.Categories[0].Items[0].Menu = "community"
	request(http.MethodPost, endpoint, b, 400)
	b.Categories[0].Items[0].Menu = "rescue"
	b.Direct = true
	request(http.MethodPost, endpoint, b, 400)
	b.Direct = false
	request(http.MethodPost, endpoint, b, 200)
	result := get("community")
	if !result.Exists || result.Admin != "" || result.Categories[0].Items[0].Menu != "rescue" {
		t.Fatalf("submenu not persisted: %+v", result)
	}
	result.Enabled = false
	request(http.MethodPost, endpoint, result, 200)
	if get("community").Enabled || get("rescue").Command != "sm_rescue" {
		t.Fatal("disabling one menu changed the other")
	}
	for _, id := range []string{"rescue", "community"} {
		if _, err := os.Stat(filepath.Join(gameDir, panelMenuPath(id))); err != nil {
			t.Fatal(err)
		}
	}
	listed := string(request(http.MethodGet, "/api/panel-menus", nil, 200))
	if !strings.Contains(listed, `"id":"rescue"`) || !strings.Contains(listed, `"id":"community","title":"Community","command":"sm_community","enabled":false`) {
		t.Fatalf("unexpected menu list: %s", listed)
	}
	request(http.MethodPost, "/api/plugin-configs/reload", map[string]string{"path": panelMenuPath("rescue"), "target": "plugin", "plugin": "l4d2_panel_menus.smx"}, 409)
}
