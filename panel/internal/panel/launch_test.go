package panel

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRCONTargetUsesBindAddress(t *testing.T) {
	for _, tc := range []struct{ bind, want string }{
		{"0.0.0.0", "127.0.0.1:27017"},
		{"127.0.0.1", "127.0.0.1:27017"},
		{"127.0.0.2", "127.0.0.2:27017"},
		{"::", "[::1]:27017"},
		{"0:0:0:0:0:0:0:0", "[::1]:27017"},
		{"::1", "[::1]:27017"},
	} {
		if got := (launchConfig{bindIP: tc.bind, port: "27017"}).rconTarget(); got != tc.want {
			t.Errorf("bind %q: got %q, want %q", tc.bind, got, tc.want)
		}
	}
}

func TestNativeLaunchIntegration(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	for name, value := range map[string]string{
		"SERVER_DIR": "runtime", "GAME_DIR": "runtime/custom-game", "MODS_DIR": "inputs/mods", "CONFIG_DIR": "inputs/config", "SRCDS_BIN": "tools/srcds-fixture",
		"BIND_IP": "127.0.0.1", "PORT": "27017", "CLIENT_PORT": "27007", "MAXPLAYERS": "12", "TICKRATE": "60", "GAMEMODE": "realism", "START_MAP": "c1m1_hotel", "SV_LAN": "TrUe",
		"EXTRA_ARGS": "+test   $(touch\tfixture-shell-ran)\n+fixture_extra secret-token",
		"HOSTNAME":   "test\";sv_cheats 1\r\n\\", "RCON_PASSWORD": "rcon-fixture", "SV_PASSWORD": "server-fixture", "SV_REGION": "3", "SV_STEAMGROUP": "42", "SV_STEAMGROUP_EXCLUSIVE": "1", "Z_DIFFICULTY": "Hard", "SV_GAMETYPES": "coop,realism",
		"SM_ADMINS": "STEAM_1:0:11,STEAM_1:0:22\tSTEAM_1:0:22", "PANEL_PASSWORD": "panel-fixture", "PANEL_OIDC_CLIENT_SECRET": "oidc-secret-fixture",
	} {
		t.Setenv(name, value)
	}
	launch, err := readLaunchConfig()
	if err != nil {
		t.Fatal(err)
	}
	game, mods, config := launch.gameDir, launch.modsDir, launch.configDir
	if launch.serverDir != filepath.Join(root, "runtime") || game != filepath.Join(root, "runtime/custom-game") || launch.binary != filepath.Join(root, "tools/srcds-fixture") {
		t.Fatalf("invalid resolved paths: %+v", launch)
	}
	put := func(dir, path, data string) { file(t, filepath.Join(dir, path), []byte(data), 0644) }
	get := func(dir, path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	link := func(dir, path, target string) {
		t.Helper()
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	assertLink := func(path, want string) {
		t.Helper()
		if got, err := os.Readlink(filepath.Join(game, path)); err != nil || got != want {
			t.Fatalf("%s: symlink target %q, err %v, want %q", path, got, err, want)
		}
	}
	missing := func(dir, path string) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(dir, path)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists (err=%v)", path, err)
		}
	}
	remove := func(dir, path string) {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}

	file(t, launch.binary, []byte(`#!/bin/sh
set -eu
[ -z "${PANEL_PASSWORD:-}" ] && [ -z "${PANEL_OIDC_CLIENT_SECRET:-}" ] || exit 9
pwd -P > fixture-cwd
printf '%s\n' "$@" > fixture-argv
printf '%s\n' 'fixture ready'
while IFS= read -r line; do
  printf '%s\n' "$line" >> fixture-input
  [ "$line" != quit ] || exit 0
done
`), 0700)
	// Pass the absolute game path to the test-only program; it is now running from SERVER_DIR.
	t.Setenv("GAME_DIR", game)
	put(game, "maps/c1m1_hotel.bsp", "")
	put(game, "motd.txt", "old message")
	put(game, "addons/sourcemod/plugins/basecommands.smx", "bundled")
	put(mods, "sourcemod/plugins/basecommands.smx", "collision")
	put(mods, "sourcemod/plugins/play.smx", "active")
	put(mods, "sourcemod/plugins/disabled/off.smx", "disabled")
	put(mods, "sourcemod/plugins/nested/other.smx", "nested")
	put(mods, "sourcemod/configs/admins_simple.ini", "overlay admins")
	put(mods, "cfg/server.cfg", "overlay config")
	put(mods, "cfg/sub/setting.cfg", "custom config")
	put(mods, "cfg/sub/README.md", "ignore")
	put(config, "server.cfg", "primary config")
	put(config, "host.txt", "server host")
	put(config, "motd.txt", "")
	put(config, "admins_simple.ini", "  // \"STEAM_1:0:22\" \"z\"\n\"STEAM_1:0:11\" \"b\"")
	for _, item := range []struct{ dir, path, name string }{
		{mods, "addons/campaign.vpk", "custom_map"},
		{mods, "addons/blocked.vpk", "skipped_map"},
		{mods, "addons/foreign.vpk", "skipped_foreign_map"},
		{game, "addons/blocked.vpk", "bundled_map"},
		{root, "third-party.vpk", "foreign_map"},
	} {
		file(t, filepath.Join(item.dir, item.path), vpkFixture(item.name, 1), 0644)
	}
	foreignTarget := filepath.Join(root, "third-party.vpk")
	link(game, "addons/foreign.vpk", foreignTarget)
	link(game, "addons/old.vpk", filepath.Join(mods, "addons/old.vpk"))
	link(game, "addons/sourcemod/plugins/old.smx", filepath.Join(mods, "sourcemod/plugins/old.smx"))

	store, err := openStats(filepath.Join(root, "launch.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.close() })
	s := &supervisor{launch: launch, stats: store, state: "stopped"}
	t.Cleanup(func() { _ = s.stop(false) })
	p := &panel{game: s, stats: store, gameDir: game, modsDir: mods, operation: make(chan struct{}, 1), ctx: t.Context()}
	handler := p.handler(newBasicAuth("secret"))
	request := func(path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	maps := func(want ...string) {
		t.Helper()
		var payload struct{ Maps []mapItem }
		if err := json.Unmarshal(request("maps", "", 200).Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(payload.Maps))
		for _, m := range payload.Maps {
			names = append(names, m.Name)
		}
		if !slices.Equal(names, want) {
			t.Fatalf("map catalog %q, want %q", names, want)
		}
	}
	maps("bundled_map", "c1m1_hotel", "foreign_map")
	request("server", `{"action":"start"}`, 204)
	for deadline := time.Now().Add(2 * time.Second); !slices.Contains(s.logs.snapshot(), "fixture ready"); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("fixture did not start: %q", s.logs.snapshot())
		}
	}
	if cwd := strings.TrimSpace(get(launch.serverDir, "fixture-cwd")); cwd != launch.serverDir {
		t.Fatalf("incorrect SRCDS cwd: %q", cwd)
	}
	wantArgs := []string{"-game", "left4dead2", "-strictportbind", "-ip", "127.0.0.1", "-port", "27017", "+clientport", "27007", "-maxplayers", "12", "-tickrate", "60", "+mp_gamemode", "realism", "+log", "on", "+map", "c1m1_hotel", "+sv_lan", "1", "+test", "$(touch", "fixture-shell-ran)", "+fixture_extra", "secret-token"}
	if args := strings.Split(strings.TrimSuffix(get(launch.serverDir, "fixture-argv"), "\n"), "\n"); !slices.Equal(args, wantArgs) {
		t.Fatalf("incorrect SRCDS argv: %q", args)
	}
	missing(launch.serverDir, "fixture-shell-ran")
	assertLink("addons/campaign.vpk", filepath.Join(mods, "addons/campaign.vpk"))
	assertLink("addons/sourcemod/plugins/play.smx", filepath.Join(mods, "sourcemod/plugins/play.smx"))
	assertLink("addons/foreign.vpk", foreignTarget)
	for _, path := range []string{"addons/old.vpk", "addons/sourcemod/plugins/old.smx", "addons/sourcemod/plugins/disabled/off.smx", "cfg/sub/README.md"} {
		missing(game, path)
	}
	for path, want := range map[string]string{
		"cfg/server.cfg": "overlay config", "host.txt": "server host", "motd.txt": "old message", "cfg/sub/setting.cfg": "custom config", "addons/sourcemod/plugins/basecommands.smx": "bundled", "addons/sourcemod/plugins/nested/other.smx": "nested",
	} {
		if got := get(game, path); got != want {
			t.Fatalf("%s: got %q, want %q", path, got, want)
		}
	}
	const admins = "addons/sourcemod/configs/admins_simple.ini"
	if got := get(game, admins); !strings.Contains(got, `"STEAM_1:0:11" "b"`) || strings.Count(got, `"STEAM_1:0:22" "99:z"`) != 1 || strings.Contains(got, `"STEAM_1:0:11" "99:z"`) {
		t.Fatalf("unexpected admins %q", got)
	}
	maps("bundled_map", "c1m1_hotel", "custom_map", "foreign_map")
	request("maps", `{"name":"custom_map"}`, 204)
	request("maps", `{"name":"skipped_map"}`, 404)
	put(mods, "cfg/server.cfg", "updated config")
	request("server", `{"action":"start"}`, 409)
	if got := get(game, "cfg/server.cfg"); got != "overlay config" {
		t.Fatal("start conflict modified live configuration")
	}
	first, _ := s.status()
	update := httptest.NewRequest(http.MethodPut, "http://localhost/api/launch-args", strings.NewReader(`{"extra_args":"+new_arg changed"}`))
	update.Header.Set("Content-Type", "application/json")
	update.SetBasicAuth("admin", "secret")
	updated := httptest.NewRecorder()
	handler.ServeHTTP(updated, update)
	if updated.Code != http.StatusOK || !p.pending {
		t.Fatalf("save launch arguments: %d %s pending=%v", updated.Code, updated.Body.String(), p.pending)
	}
	request("mods", `{"kind":"vpk","name":"campaign.vpk","enabled":false}`, 204)
	request("mods", `{"kind":"smx","name":"play.smx","enabled":false}`, 204)
	maps("bundled_map", "c1m1_hotel", "foreign_map")
	remove(config, "admins_simple.ini")
	remove(mods, "sourcemod/configs/admins_simple.ini")
	t.Setenv("SM_ADMINS", "STEAM_1:0:33")
	t.Setenv("SV_PASSWORD", "")
	request("server", `{"action":"restart"}`, 204)
	second, _ := s.status()
	if second.PID == 0 || second.PID == first.PID || second.State != "running" || p.pending {
		t.Fatalf("restart did not activate prepared state: %+v", second)
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		args := get(launch.serverDir, "fixture-argv")
		if strings.Contains(args, "+new_arg\nchanged\n") && !strings.Contains(args, "+fixture_extra\n") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart did not use saved arguments: %q", args)
		}
	}
	missing(game, "addons/campaign.vpk")
	missing(game, "addons/sourcemod/plugins/play.smx")
	if got := get(game, "cfg/server.cfg"); got != "updated config" {
		t.Fatalf("failed to refresh config: %q", got)
	}
	if got := get(game, admins); strings.Contains(got, `"STEAM_1:0:22" "99:z"`) || !strings.Contains(got, `"STEAM_1:0:33" "99:z"`) || !strings.Contains(got, `"STEAM_1:0:11" "b"`) {
		t.Fatalf("removed env administrator or manual administrator was not handled: %q", got)
	}
	if !strings.Contains(get(launch.serverDir, "fixture-input"), "changelevel custom_map\n") {
		t.Fatal("changelevel did not reach the child")
	}
	request("mods", `{"kind":"vpk","name":"campaign.vpk","enabled":true}`, 204)
	request("mods", `{"kind":"smx","name":"play.smx","enabled":true}`, 204)
	maps("bundled_map", "c1m1_hotel", "foreign_map")
	request("server", `{"action":"restart"}`, 204)
	assertLink("addons/sourcemod/plugins/play.smx", filepath.Join(mods, "sourcemod/plugins/play.smx"))
	maps("bundled_map", "c1m1_hotel", "custom_map", "foreign_map")
	if logs := request("logs", "", 200).Body.String(); strings.Contains(logs, "secret-token") || strings.Contains(logs, "rcon-fixture") || strings.Contains(logs, "panel-fixture") || strings.Contains(logs, "oidc-secret-fixture") {
		t.Fatal("launch secrets appeared in dashboard logs")
	}

	request("server", `{"action":"stop"}`, 204)
	remove(game, "cfg/server.cfg")
	put(root, "outside.cfg", "untouched")
	link(game, "cfg/server.cfg", filepath.Join(root, "outside.cfg"))
	response := request("server", `{"action":"start"}`, 500)
	if !strings.Contains(response.Body.String(), "prepare game files") || get(root, "outside.cfg") != "untouched" {
		t.Fatalf("unsafe prep did not fail safely: %s", response.Body.String())
	}
	status := request("status", "", 200)
	if !strings.Contains(status.Body.String(), `"state":"crashed"`) || !strings.Contains(status.Body.String(), `"pid":0`) {
		t.Fatalf("prep failure spawned a game or disabled the dashboard: %s", status.Body.String())
	}
	maps("bundled_map", "c1m1_hotel", "custom_map", "foreign_map")
	remove(game, "cfg/server.cfg")
	request("server", `{"action":"start"}`, 204)
}

func TestLegacyServerConfigMigration(t *testing.T) {
	root := t.TempDir()
	game := filepath.Join(root, "game")
	mods := filepath.Join(root, "mods")
	config := filepath.Join(root, "config")
	file(t, filepath.Join(config, "server.cfg"), []byte("legacy settings\n"), 0644)
	launch := launchConfig{gameDir: game, modsDir: mods, configDir: config}
	logs := &logRing{}
	if err := launch.prepare(logs); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(config, "server.cfg"), filepath.Join(mods, "cfg/server.cfg"), filepath.Join(game, "cfg/server.cfg")} {
		data, err := os.ReadFile(name)
		if err != nil || string(data) != "legacy settings\n" {
			t.Fatalf("%s = %q, err=%v", name, data, err)
		}
	}
	file(t, filepath.Join(config, "server.cfg"), []byte("later legacy change\n"), 0644)
	if err := launch.prepare(logs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(game, "cfg/server.cfg"))
	if err != nil || string(data) != "legacy settings\n" {
		t.Fatalf("overlay did not retain precedence: %q, err=%v", data, err)
	}
	if !strings.Contains(strings.Join(logs.snapshot(), "\n"), "takes precedence") {
		t.Fatal("expected warning about retained legacy config")
	}
}
