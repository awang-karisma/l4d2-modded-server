package panel

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParsePluginConfigPath(t *testing.T) {
	allowed := []string{
		"cfg/server.cfg",
		"cfg/sourcemod/sourcemod.cfg",
		"cfg/sourcemod/sub/l4d2_plugin.cfg",
		"addons/sourcemod/configs/core.cfg",
		"addons/sourcemod/configs/advertisements.txt",
		"addons/sourcemod/configs/custom/settings.json",
		"addons/sourcemod/configs/weapon.ini",
		"addons/sourcemod/configs/items.kv",
		"addons/sourcemod/configs/items.vdf",
		"addons/sourcemod/configs/rules.yaml",
		"addons/sourcemod/configs/rules.yml",
		"addons/sourcemod/configs/rules.toml",
	}
	for _, p := range allowed {
		if _, _, canonical, ok := parsePluginConfigPath(p); !ok || canonical != p {
			t.Errorf("expected %q to be allowed, got ok=%v canonical=%q", p, ok, canonical)
		}
	}

	denied := []string{
		"",
		"/",
		"cfg/autoexec.cfg",
		"cfg/sourcemod",
		"cfg/sourcemod/",
		"cfg/sourcemod/.gitkeep",
		"cfg/sourcemod/.hidden/test.cfg",
		"cfg/sourcemod/README.md",
		"cfg/sourcemod/.cfg",
		"cfg/sourcemod/noext",
		"cfg/sourcemod/script.sh",
		"cfg/sourcemod/../server.cfg",
		"cfg/sourcemod//sourcemod.cfg",
		`cfg\sourcemod\sourcemod.cfg`,
		"cfg/sourcemod/bad\x00.cfg",
		"addons/sourcemod/configs/admins_simple.ini",
		"addons/sourcemod/configs/ADMINS_SIMPLE.INI",
		"addons/sourcemod/configs/README.md",
		"addons/sourcemod/configs/.gitkeep",
		"addons/sourcemod/configs/geoip/GeoLite2.mmdb",
		"addons/sourcemod/configs/sql-init-scripts/mysql/create_admins.sql",
		"addons/sourcemod/plugins/l4d2_panel_bridge.smx",
		"addons/sourcemod/scripting/l4d2_panel_bridge.sp",
		"addons/sourcemod/extensions/geoip.ext.so",
		"config/server.cfg",
		"host.txt",
		"motd.txt",
	}
	for _, p := range denied {
		if _, _, _, ok := parsePluginConfigPath(p); ok {
			t.Errorf("expected %q to be denied", p)
		}
	}
}

func TestPluginConfigsLifecycleAndSecurity(t *testing.T) {
	dir := t.TempDir()
	gameDir := filepath.Join(dir, "left4dead2")
	modsDir := filepath.Join(dir, "mods")
	configDir := filepath.Join(dir, "config")
	stats, err := openStats(filepath.Join(dir, "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()

	// Seed gameDir files (built-in + runtime-generated) and forbidden files.
	file(t, filepath.Join(gameDir, "addons/sourcemod/configs/core.cfg"), []byte("\"Core\"\n{\n\t\"Logging\" \"on\"\n}\n"), 0644)
	file(t, filepath.Join(gameDir, "addons/sourcemod/configs/admins_simple.ini"), []byte("\"STEAM_1:0:1\" \"99:z\"\n"), 0644)
	file(t, filepath.Join(gameDir, "addons/sourcemod/configs/geoip/GeoIP.mmdb"), []byte{0, 1, 2, 3}, 0644)
	file(t, filepath.Join(gameDir, "cfg/sourcemod/runtime_plugin.cfg"), []byte("sm_runtime_cvar \"1\"\n"), 0644)
	file(t, filepath.Join(gameDir, "cfg/server.cfg"), []byte("hostname \"Base\"\n"), 0644)

	// Seed modsDir overlay files (including an unstarted file and an ignored symlink).
	file(t, filepath.Join(modsDir, "cfg/sourcemod/overlay_plugin.cfg"), []byte("sm_overlay_cvar \"1\"\n"), 0644)
	file(t, filepath.Join(modsDir, "cfg/server.cfg"), []byte("hostname \"Overlay\"\n"), 0644)
	file(t, filepath.Join(modsDir, "sourcemod/configs/nested/custom.json"), []byte("{\"enabled\":true}\n"), 0644)
	file(t, filepath.Join(modsDir, "sourcemod/configs/.gitkeep"), []byte{}, 0644)
	file(t, filepath.Join(dir, "secret.txt"), []byte("secret"), 0644)
	if err := os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(modsDir, "sourcemod/configs/escape.cfg")); err != nil {
		t.Fatal(err)
	}

	p := &panel{
		game:      &supervisor{launch: launchConfig{gameDir: gameDir, modsDir: modsDir, configDir: configDir}, stats: stats, state: "stopped"},
		stats:     stats,
		gameDir:   gameDir,
		modsDir:   modsDir,
		operation: make(chan struct{}, 1),
		ctx:       t.Context(),
	}
	handler := p.handler(newBasicAuth("secret"))

	req := func(method, target string, body any) *httptest.ResponseRecorder {
		var r *http.Request
		if body != nil {
			raw, _ := json.Marshal(body)
			r = httptest.NewRequest(method, target, bytes.NewReader(raw))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Origin", "http://localhost:8080")
		} else {
			r = httptest.NewRequest(method, target, nil)
		}
		r.Host = "localhost:8080"
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// 1. List only allowed plugin config files.
	w := req(http.MethodGet, "/api/plugin-configs", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Files []pluginConfigEntry `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	gotPaths := make([]string, 0, len(listResp.Files))
	for _, f := range listResp.Files {
		gotPaths = append(gotPaths, f.Path)
	}
	wantPaths := []string{
		"addons/sourcemod/configs/core.cfg",
		"addons/sourcemod/configs/nested/custom.json",
		"cfg/server.cfg",
		"cfg/sourcemod/overlay_plugin.cfg",
		"cfg/sourcemod/runtime_plugin.cfg",
	}
	if strings.Join(gotPaths, ",") != strings.Join(wantPaths, ",") {
		t.Fatalf("listed paths = %v, want %v", gotPaths, wantPaths)
	}
	w = req(http.MethodGet, "/api/plugin-configs/file?path=cfg/server.cfg", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("read server config status %d: %s", w.Code, w.Body.String())
	}
	var serverFile pluginConfigFile
	if err := json.Unmarshal(w.Body.Bytes(), &serverFile); err != nil {
		t.Fatal(err)
	}
	if serverFile.Content != "hostname \"Overlay\"\n" || serverFile.Source != "overlay" || !serverFile.CanReloadConfig || serverFile.ConfigReloadHint != "exec server.cfg" || serverFile.CanReloadPlugin {
		t.Fatalf("unexpected server config: %+v", serverFile)
	}

	// 2. Deny reading symlinks and admins_simple.ini.
	for _, bad := range []string{
		"addons/sourcemod/configs/escape.cfg",
		"addons/sourcemod/configs/admins_simple.ini",
		"../secret.txt",
	} {
		w := req(http.MethodGet, "/api/plugin-configs/file?path="+bad, nil)
		if w.Code != http.StatusBadRequest && w.Code != http.StatusNotFound {
			t.Fatalf("expected 400/404 for %q, got %d: %s", bad, w.Code, w.Body.String())
		}
	}

	// 3. Deny creating a non-existent file.
	w = req(http.MethodPost, "/api/plugin-configs/file", map[string]string{
		"path":    "cfg/sourcemod/brand_new.cfg",
		"content": "sm_new 1\n",
	})
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for creating new file, got %d: %s", w.Code, w.Body.String())
	}

	// 4. Reject NUL bytes and oversized payloads.
	w = req(http.MethodPost, "/api/plugin-configs/file", map[string]string{
		"path":    "cfg/sourcemod/runtime_plugin.cfg",
		"content": "abc\x00def",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for NUL byte, got %d: %s", w.Code, w.Body.String())
	}
	w = req(http.MethodPost, "/api/plugin-configs/file", map[string]string{
		"path":    "cfg/sourcemod/runtime_plugin.cfg",
		"content": strings.Repeat("a", maxPluginConfigBytes+1),
	})
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized content, got %d: %s", w.Code, w.Body.String())
	}

	// 5. Modify an overlay file and a runtime file: verify SQLite + gameDir updated, modsDir untouched.
	w = req(http.MethodPost, "/api/plugin-configs/file", map[string]string{
		"path":    "cfg/sourcemod/overlay_plugin.cfg",
		"content": "sm_overlay_cvar \"2\"\n",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("save overlay status %d: %s", w.Code, w.Body.String())
	}
	w = req(http.MethodPost, "/api/plugin-configs/file", map[string]string{
		"path":    "cfg/sourcemod/runtime_plugin.cfg",
		"content": "sm_runtime_cvar \"99\"\n",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("save runtime status %d: %s", w.Code, w.Body.String())
	}
	w = req(http.MethodPost, "/api/plugin-configs/file", map[string]string{
		"path": "cfg/server.cfg", "content": "hostname \"Panel\"\n",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("save server config status %d: %s", w.Code, w.Body.String())
	}
	serverOverlay, err := os.ReadFile(filepath.Join(modsDir, "cfg/server.cfg"))
	if err != nil || string(serverOverlay) != "hostname \"Overlay\"\n" {
		t.Fatalf("server overlay changed: %q (err=%v)", serverOverlay, err)
	}
	// Verify modsDir remained untouched while gameDir has the new content.
	modsBytes, err := os.ReadFile(filepath.Join(modsDir, "cfg/sourcemod/overlay_plugin.cfg"))
	if err != nil || string(modsBytes) != "sm_overlay_cvar \"1\"\n" {
		t.Fatalf("modsDir should stay untouched, got %q (err=%v)", modsBytes, err)
	}
	gameBytes, err := os.ReadFile(filepath.Join(gameDir, "cfg/sourcemod/overlay_plugin.cfg"))
	if err != nil || string(gameBytes) != "sm_overlay_cvar \"2\"\n" {
		t.Fatalf("gameDir should reflect saved edit, got %q (err=%v)", gameBytes, err)
	}

	// 6. Simulate container rebuild (wipe gameDir/cfg/sourcemod) and verify prepareWithState reapplies SQLite overrides on top of modsDir overlay.
	if err := os.RemoveAll(filepath.Join(gameDir, "cfg/sourcemod")); err != nil {
		t.Fatal(err)
	}
	overrides, err := listPluginConfigOverrides(stats.db)
	if err != nil {
		t.Fatal(err)
	}
	launch := launchConfig{gameDir: gameDir, modsDir: modsDir, configDir: configDir}
	if err := launch.prepareWithState(&logRing{}, nil, overrides); err != nil {
		t.Fatal(err)
	}
	reappliedOverlay, err := os.ReadFile(filepath.Join(gameDir, "cfg/sourcemod/overlay_plugin.cfg"))
	if err != nil || string(reappliedOverlay) != "sm_overlay_cvar \"2\"\n" {
		t.Fatalf("expected panel override to win over overlay on boot, got %q (err=%v)", reappliedOverlay, err)
	}
	reappliedRuntime, err := os.ReadFile(filepath.Join(gameDir, "cfg/sourcemod/runtime_plugin.cfg"))
	if err != nil || string(reappliedRuntime) != "sm_runtime_cvar \"99\"\n" {
		t.Fatalf("expected panel runtime edit to survive rebuild, got %q (err=%v)", reappliedRuntime, err)
	}
	serverConfig, err := os.ReadFile(filepath.Join(gameDir, "cfg/server.cfg"))
	if err != nil || string(serverConfig) != "hostname \"Panel\"\n" {
		t.Fatalf("expected server config override after restart, got %q (err=%v)", serverConfig, err)
	}
	w = req(http.MethodPost, "/api/plugin-configs/reset", map[string]string{"path": "cfg/server.cfg"})
	if w.Code != http.StatusOK {
		t.Fatalf("reset server config status %d: %s", w.Code, w.Body.String())
	}
	serverConfig, err = os.ReadFile(filepath.Join(gameDir, "cfg/server.cfg"))
	if err != nil || string(serverConfig) != "hostname \"Overlay\"\n" {
		t.Fatalf("expected restored server overlay, got %q (err=%v)", serverConfig, err)
	}

	// 7. Reset overlay_plugin.cfg back to mods/ overlay; reject reset for runtime-only file.
	w = req(http.MethodPost, "/api/plugin-configs/reset", map[string]string{
		"path": "cfg/sourcemod/runtime_plugin.cfg",
	})
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 resetting file without overlay, got %d", w.Code)
	}
	w = req(http.MethodPost, "/api/plugin-configs/reset", map[string]string{
		"path": "cfg/sourcemod/overlay_plugin.cfg",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("reset overlay status %d: %s", w.Code, w.Body.String())
	}
	restored, err := os.ReadFile(filepath.Join(gameDir, "cfg/sourcemod/overlay_plugin.cfg"))
	if err != nil || string(restored) != "sm_overlay_cvar \"1\"\n" {
		t.Fatalf("expected restored overlay content, got %q (err=%v)", restored, err)
	}
}

func TestPluginConfigReloadClassificationAndExecution(t *testing.T) {
	dir := t.TempDir()
	gameDir := filepath.Join(dir, "left4dead2")
	modsDir := filepath.Join(dir, "mods")
	configDir := filepath.Join(dir, "config")
	stats, err := openStats(filepath.Join(dir, "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()

	file(t, filepath.Join(gameDir, "cfg/sourcemod/l4d2_multislots.cfg"), []byte("sm_cvar 1\n"), 0644)
	file(t, filepath.Join(gameDir, "cfg/sourcemod/notes.txt"), []byte("readme\n"), 0644)
	file(t, filepath.Join(gameDir, "addons/sourcemod/configs/admin_groups.cfg"), []byte("\"Groups\" {}\n"), 0644)
	file(t, filepath.Join(gameDir, "addons/sourcemod/configs/core.cfg"), []byte("\"Core\" {}\n"), 0644)
	file(t, filepath.Join(gameDir, "addons/sourcemod/configs/custom/advertisements.txt"), []byte("\"Advertisements\" {}\n"), 0644)
	file(t, filepath.Join(gameDir, "addons/sourcemod/plugins/l4d2_panel_bridge.smx"), []byte("smx"), 0644)
	file(t, filepath.Join(gameDir, adminMenuPath), []byte(`"Commands" {}`), 0644)
	file(t, filepath.Join(gameDir, "addons/sourcemod/plugins/adminmenu.smx"), []byte("smx"), 0644)
	file(t, filepath.Join(modsDir, "sourcemod/plugins/l4d2_multislots.smx"), []byte("smx"), 0644)
	file(t, filepath.Join(modsDir, "sourcemod/plugins/advertisements.smx"), []byte("smx"), 0644)
	file(t, filepath.Join(modsDir, "sourcemod/plugins/disabled/off_plugin.smx"), []byte("smx"), 0644)

	command := filepath.Join(dir, "game")
	file(t, command, []byte("#!/bin/sh\nwhile IFS= read -r line; do\n  printf 'cmd: %s\\n' \"$line\"\n  if [ \"$line\" = 'quit' ]; then exit 0; fi\ndone\n"), 0700)
	launch := launchConfig{serverDir: dir, gameDir: gameDir, modsDir: modsDir, configDir: configDir, binary: command}
	sup := &supervisor{launch: launch, stats: stats, state: "stopped"}
	p := &panel{
		game:      sup,
		stats:     stats,
		gameDir:   gameDir,
		modsDir:   modsDir,
		operation: make(chan struct{}, 1),
		ctx:       t.Context(),
	}
	handler := p.handler(newBasicAuth("secret"))

	req := func(method, target string, body any) *httptest.ResponseRecorder {
		var r *http.Request
		if body != nil {
			raw, _ := json.Marshal(body)
			r = httptest.NewRequest(method, target, bytes.NewReader(raw))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Origin", "http://localhost:8080")
		} else {
			r = httptest.NewRequest(method, target, nil)
		}
		r.Host = "localhost:8080"
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// List returns enabled non-bridge plugins only.
	w := req(http.MethodGet, "/api/plugin-configs", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Plugins []string `json:"plugins"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if strings.Join(listResp.Plugins, ",") != "adminmenu.smx,advertisements.smx,l4d2_multislots.smx" {
		t.Fatalf("plugins = %v", listResp.Plugins)
	}

	// Verify reload classification per config type.
	for _, tc := range []struct {
		path      string
		canCfg    bool
		hint      string
		canPlugin bool
		suggested string
	}{
		{"cfg/sourcemod/l4d2_multislots.cfg", true, "exec sourcemod/l4d2_multislots.cfg", true, "l4d2_multislots.smx"},
		{"cfg/sourcemod/notes.txt", false, "", true, ""},
		{"addons/sourcemod/configs/admin_groups.cfg", true, "sm_reloadadmins", false, ""},
		{"addons/sourcemod/configs/core.cfg", false, "", false, ""},
		{"addons/sourcemod/configs/custom/advertisements.txt", false, "", true, "advertisements.smx"},
		{adminMenuPath, false, "", true, ""},
	} {
		w := req(http.MethodGet, "/api/plugin-configs/file?path="+tc.path, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("read %s status %d: %s", tc.path, w.Code, w.Body.String())
		}
		var f pluginConfigFile
		if err := json.Unmarshal(w.Body.Bytes(), &f); err != nil {
			t.Fatal(err)
		}
		if f.CanReloadConfig != tc.canCfg || f.ConfigReloadHint != tc.hint || f.CanReloadPlugin != tc.canPlugin || f.SuggestedPlugin != tc.suggested {
			t.Fatalf("classification for %s = (%v, %q, %v, %q), want (%v, %q, %v, %q)",
				tc.path, f.CanReloadConfig, f.ConfigReloadHint, f.CanReloadPlugin, f.SuggestedPlugin,
				tc.canCfg, tc.hint, tc.canPlugin, tc.suggested)
		}
	}

	// Reject reload while server is stopped.
	menuReload := map[string]string{"path": adminMenuPath, "target": "plugin", "plugin": "adminmenu.smx"}
	w = req(http.MethodPost, "/api/plugin-configs/reload", menuReload)
	if w.Code != http.StatusConflict {
		t.Fatalf("admin menu reload while stopped got %d: %s", w.Code, w.Body.String())
	}
	w = req(http.MethodPost, "/api/plugin-configs/reload", map[string]string{
		"path":   "cfg/sourcemod/l4d2_multislots.cfg",
		"target": "config",
	})
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 when server stopped, got %d: %s", w.Code, w.Body.String())
	}

	// Start mock server and verify allowed vs disallowed reloads.
	completeGameSetup(t, stats.db)
	if err := sup.start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.stop(false) })

	// Disallow config reload for non-exec plugin config.
	w = req(http.MethodPost, "/api/plugin-configs/reload", map[string]string{
		"path":   "addons/sourcemod/configs/custom/advertisements.txt",
		"target": "config",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported config reload, got %d", w.Code)
	}

	// Disallow disabled/unknown plugin reload.
	w = req(http.MethodPost, "/api/plugin-configs/reload", map[string]string{
		"path":   "addons/sourcemod/configs/custom/advertisements.txt",
		"target": "plugin",
		"plugin": "off_plugin.smx",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disabled plugin reload, got %d", w.Code)
	}

	// Execute config reload (cfg/sourcemod/*.cfg -> exec, admin_groups.cfg -> sm_reloadadmins).
	w = req(http.MethodPost, "/api/plugin-configs/reload", map[string]string{
		"path":   "cfg/sourcemod/l4d2_multislots.cfg",
		"target": "config",
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"exec sourcemod/l4d2_multislots.cfg"`) {
		t.Fatalf("exec reload got %d: %s", w.Code, w.Body.String())
	}
	w = req(http.MethodPost, "/api/plugin-configs/reload", map[string]string{
		"path":   "addons/sourcemod/configs/admin_groups.cfg",
		"target": "config",
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sm_reloadadmins"`) {
		t.Fatalf("admin reload got %d: %s", w.Code, w.Body.String())
	}

	// Execute plugin reload.
	w = req(http.MethodPost, "/api/plugin-configs/reload", map[string]string{
		"path":   "addons/sourcemod/configs/custom/advertisements.txt",
		"target": "plugin",
		"plugin": "advertisements.smx",
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sm plugins reload advertisements.smx"`) {
		t.Fatalf("plugin reload got %d: %s", w.Code, w.Body.String())
	}

	w = req(http.MethodPost, "/api/plugin-configs/reload", menuReload)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sm plugins reload adminmenu.smx"`) {
		t.Fatalf("admin menu reload got %d: %s", w.Code, w.Body.String())
	}
	for deadline := time.Now().Add(2 * time.Second); !slices.Contains(sup.logs.snapshot(), "cmd: sm plugins reload adminmenu.smx"); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("reload command did not reach game console: %q", sup.logs.snapshot())
		}
	}
}
