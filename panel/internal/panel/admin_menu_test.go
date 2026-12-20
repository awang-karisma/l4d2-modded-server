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

func TestAdminMenuKeyValues(t *testing.T) {
	raw := `// Operator config
	"Commands" {
		"PlayerCommands" {
			"Player tools" {
				"cmd" "sm_example #1 @2 #3 @4 #5 @6 \"with spaces\""
				"admin" "sm_kick"
				"execute" "player"
				"2" { "type" "onoff" }
				"1" { "type" "player" "title" "Choose player" "method" "userid" }
				"3" { "type" "groupplayer" "method" "steamid" }
				"4" { "type" "group" }
				"5" { "type" "mapcycle" "path" "cfg/custom-mapcycle.txt" }
				"6" { "type" "list" "1" "8" "1." "Eight" "2" "16" "2*" "sm_ban" }
			}
		}
	}`
	menu, err := parseAdminMenu(raw)
	if err != nil {
		t.Fatal(err)
	}
	item := menu[0].Items[0]
	if item.Steps[0].Type != "player" || item.Steps[0].Method != "userid" || item.Steps[1].Type != "onoff" || item.Steps[5].Options[1].Admin != "sm_ban" {
		t.Fatalf("incorrect argument order or access: %+v", item)
	}
	rendered, err := renderAdminMenu(menu)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := parseAdminMenu(rendered)
	if err != nil || !reflect.DeepEqual(reloaded, menu) {
		t.Fatalf("round trip: %+v, %v", reloaded, err)
	}

	for _, raw := range []string{
		`#include "other.txt"`,
		`Commands { Demo { Entry { cmd "sm_kick #1" 2 { type onoff } } } }`,
		`Commands { Demo { Entry { cmd "sm_kick #1" 1 { type list 1 "yes" 3 "no" } } } }`,
		`Commands { Demo { Entry { cmd "sm_kick #1" unknown "value" } } }`,
		`Commands { Demo { Entry { cmd "sm_kick #1" CMD "sm_ban #1" } } }`,
		`Commands { Demo { Entry { cmd "unterminated`,
	} {
		if _, err := parseAdminMenu(raw); err == nil {
			t.Errorf("accepted unsupported config: %s", raw)
		}
	}
}

func TestAdminMenuRejectsUnsafeOrInvalidArguments(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func(*adminMenuItem)
	}{
		{"missing step", "matching argument menu", func(i *adminMenuItem) { i.Command = "sm_respawn #2" }},
		{"unused step", "needs a #1", func(i *adminMenuItem) { i.Command = "sm_respawn" }},
		{"quoted placeholder", "unquoted, standalone", func(i *adminMenuItem) { i.Command = `sm_respawn "#1"` }},
		{"chained commands", "single command", func(i *adminMenuItem) { i.Command += ";quit" }},
		{"server without access", "explicit access", func(i *adminMenuItem) { i.Execute, i.Admin = "server", "" }},
		{"server groups", "require player execution", func(i *adminMenuItem) { i.Execute, i.Steps[0].Type = "server", "groupplayer" }},
		{"player name", "player ID method", func(i *adminMenuItem) { i.Steps[0].Method = "name" }},
		{"oversized expansion", "after argument substitution", func(i *adminMenuItem) { i.Command += " " + strings.Repeat("x", 235) }},
		{"invalid list substitution", "safe value", func(i *adminMenuItem) {
			i.Steps[0] = adminMenuStep{Type: "list", Options: []adminMenuOption{{Value: `unsafe;value`}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			menu := defaultAdminMenu()
			tc.change(&menu[0].Items[0])
			if _, err := renderAdminMenu(menu); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestAdminMenuBuilderLifecycle(t *testing.T) {
	dir := t.TempDir()
	gameDir, modsDir := filepath.Join(dir, "game"), filepath.Join(dir, "mods")
	file(t, filepath.Join(gameDir, "addons/sourcemod/configs/core.cfg"), []byte{}, 0644)
	stats, err := openStats(filepath.Join(dir, "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	p := &panel{stats: stats, gameDir: gameDir, modsDir: modsDir, operation: make(chan struct{}, 1), ctx: t.Context()}
	handler := p.handler(newBasicAuth("secret"))
	request := func(method, path string, body any, authenticated bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if authenticated {
			r.SetBasicAuth("admin", "secret")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	const endpoint = "/api/admin-menu"
	request(http.MethodGet, endpoint, nil, false, 401)
	get := func() adminMenuResponse {
		t.Helper()
		w := request(http.MethodGet, endpoint, nil, true, 200)
		var result adminMenuResponse
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	save := func(model adminMenuResponse, want int) {
		t.Helper()
		request(http.MethodPost, endpoint, map[string]any{"categories": model.Categories, "revision": model.Revision}, true, want)
	}
	starter := get()
	if !starter.Starter || starter.Categories[0].Items[0].Command != "sm_respawn #1" {
		t.Fatalf("unexpected starter: %+v", starter)
	}
	save(starter, 200)
	path := filepath.Join(gameDir, adminMenuPath)
	content, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(content), `"cmd" "sm_respawn #1"`) || !strings.Contains(string(content), `"method" "userid"`) || !strings.Contains(string(content), `"execute" "player"`) {
		t.Fatalf("respawn config: %s, %v", content, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(gameDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	overrides, err := listPluginConfigOverrides(stats.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := syncPluginConfigs(root, true, overrides); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(restored, content) {
		t.Fatalf("restart sync: %s, %v", restored, err)
	}
	current := get()
	if current.Starter || !reflect.DeepEqual(current.Categories, starter.Categories) {
		t.Fatalf("unexpected saved menu: %+v", current)
	}
	save(starter, 409)
	current.Categories = []adminMenuCategory{}
	save(current, 200)
	if result := get(); result.Starter || len(result.Categories) != 0 {
		t.Fatalf("removed menu was reseeded: %+v", result)
	}

	current = get()
	const unsupported = `#include "custom.txt"`
	request(http.MethodPost, "/api/plugin-configs/file", map[string]string{"path": adminMenuPath, "content": unsupported}, true, 200)
	request(http.MethodGet, endpoint, nil, true, 409)
	save(current, 409)
	unchanged, err := os.ReadFile(path)
	if err != nil || string(unchanged) != unsupported {
		t.Fatalf("unsupported config overwritten: %s, %v", unchanged, err)
	}
	file(t, filepath.Join(modsDir, "sourcemod/configs/dynamicmenu/menu.ini"), nil, 0644)
	w := request(http.MethodGet, endpoint, nil, true, 409)
	if !strings.Contains(w.Body.String(), "dynamicmenu/menu.ini") {
		t.Fatalf("legacy config ignored: %s", w.Body)
	}
}
