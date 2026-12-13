package panel

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseSteamIdentity(t *testing.T) {
	valid := []struct {
		in      string
		steam2  string
		steam64 string
	}{
		{"76561197960265729", "STEAM_1:1:0", "76561197960265729"},
		{" 76561197960265750 ", "STEAM_1:0:11", "76561197960265750"},
		{"STEAM_0:0:11", "STEAM_1:0:11", "76561197960265750"},
		{"STEAM_1:0:11", "STEAM_1:0:11", "76561197960265750"},
		{"STEAM_0:1:0", "STEAM_1:1:0", "76561197960265729"},
		{"[U:1:22]", "STEAM_1:0:11", "76561197960265750"},
		{"U:1:22", "STEAM_1:0:11", "76561197960265750"},
		{"[U:1:4294967295]", "STEAM_1:1:2147483647", "76561202255233023"},
		{"STEAM_1:1:2147483647", "STEAM_1:1:2147483647", "76561202255233023"},
		{"76561202255233023", "STEAM_1:1:2147483647", "76561202255233023"},
	}
	for _, tc := range valid {
		s2, s64, ok := parseSteamIdentity(tc.in)
		if !ok || s2 != tc.steam2 || s64 != tc.steam64 {
			t.Fatalf("parseSteamIdentity(%q) = (%q, %q, %v), want (%q, %q, true)", tc.in, s2, s64, ok, tc.steam2, tc.steam64)
		}
	}

	invalid := []string{
		"",
		"   ",
		"0",
		"BOT",
		"Ada",
		`"STEAM_1:0:11"`,
		"STEAM_1:0:11\n",
		"STEAM_1:0:0",
		"STEAM_0:0:0",
		"STEAM_2:0:11",
		"STEAM_1:2:11",
		"STEAM_1:0:2147483648",
		"[U:1:0]",
		"U:1:0",
		"[U:1:22",
		"U:1:22]",
		"U:1:4294967296",
		"76561197960265728",
		"76561202255233024",
		"7656119796026575",
	}
	for _, raw := range invalid {
		if s2, s64, ok := parseSteamIdentity(raw); ok {
			t.Fatalf("parseSteamIdentity(%q) unexpectedly succeeded: (%q, %q)", raw, s2, s64)
		}
	}
}

func TestValidAdminFlagsAndSanitizeName(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"99:z", "99:z"},
		{" 50:abcdef ", "50:abcdef"},
		{"0:b", "0:b"},
		{"z", "z"},
		{"b", "b"},
		{"abcdefghijklmnopqrstz", "abcdefghijklmnopqrstz"},
	}
	for _, tc := range valid {
		got, ok := validAdminFlags(tc.in)
		if !ok || got != tc.want {
			t.Fatalf("validAdminFlags(%q) = (%q, %v), want (%q, true)", tc.in, got, ok, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		":z",
		"100:z",
		"-1:z",
		"99:",
		"u",
		"99:u",
		"99:z b",
		`"99:z"`,
		"99:z\n",
		"99:" + strings.Repeat("a", 30),
	}
	for _, raw := range invalid {
		if got, ok := validAdminFlags(raw); ok {
			t.Fatalf("validAdminFlags(%q) unexpectedly succeeded: %q", raw, got)
		}
	}

	if got := sanitizeAdminName("  Alice\x00\n\tBob  "); got != "AliceBob" {
		t.Fatalf("sanitizeAdminName control chars: got %q", got)
	}
	long := strings.Repeat("é", 70) // 140 bytes UTF-8
	gotLong := sanitizeAdminName(long)
	if len(gotLong) != 128 {
		t.Fatalf("sanitizeAdminName length = %d, want 128", len(gotLong))
	}
}

func TestStatsLastSeenMigrationAndAdminsCRUD(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")

	// Create a legacy database without last_seen or sm_admins.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`CREATE TABLE players (
		steam_id INTEGER PRIMARY KEY, name TEXT NOT NULL,
		points INTEGER NOT NULL, common_kills INTEGER NOT NULL,
		special_kills INTEGER NOT NULL, headshots INTEGER NOT NULL,
		revives INTEGER NOT NULL, campaigns INTEGER NOT NULL
	);
	INSERT INTO players VALUES (76561197960265729, 'Legacy', 10, 10, 0, 0, 0, 0);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	stats, err := openStats(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	// Verify last_seen migration and new batch updates last_seen.
	stats.offer("[L4D2STATS/2] seen 1 76561197960265750 426f62") // Bob
	if err := stats.close(); err != nil {
		t.Fatal(err)
	}
	stats, err = openStats(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()

	history, err := stats.playerHistory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 {
		t.Fatalf("expected 2 history rows, got %d: %+v", len(history), history)
	}
	if history[0].SteamID != "76561197960265750" || history[0].Steam2 != "STEAM_1:0:11" || history[0].Name != "Bob" || history[0].LastSeen <= 0 {
		t.Fatalf("unexpected first history row: %+v", history[0])
	}
	if history[1].SteamID != "76561197960265729" || history[1].Steam2 != "STEAM_1:1:0" || history[1].LastSeen != 0 {
		t.Fatalf("unexpected legacy history row: %+v", history[1])
	}

	// Test sm_admins CRUD.
	if err := upsertPanelAdmin(stats.db, panelAdmin{
		Steam2: "STEAM_1:0:11", SteamID: "76561197960265750", Name: "Bob", Flags: "99:z", UpdatedAt: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := upsertPanelAdmin(stats.db, panelAdmin{
		Steam2: "STEAM_1:0:11", SteamID: "76561197960265750", Name: "", Flags: "50:abcdef", UpdatedAt: 200,
	}); err != nil {
		t.Fatal(err)
	}
	admins, err := listPanelAdmins(stats.db)
	if err != nil {
		t.Fatal(err)
	}
	if len(admins) != 1 || admins[0].Flags != "50:abcdef" || admins[0].Name != "Bob" || admins[0].UpdatedAt != 200 {
		t.Fatalf("unexpected admins after upsert: %+v", admins)
	}
	removed, err := removePanelAdmin(stats.db, "STEAM_1:0:11")
	if err != nil || !removed {
		t.Fatalf("removePanelAdmin = (%v, %v), want (true, nil)", removed, err)
	}
	admins, err = listPanelAdmins(stats.db)
	if err != nil || len(admins) != 0 {
		t.Fatalf("expected empty admins after remove, got (%+v, %v)", admins, err)
	}
}

func TestSyncAdminsPrecedenceAndDeduplication(t *testing.T) {
	dir := t.TempDir()
	configDir := filepath.Join(dir, "config")
	gameDir := filepath.Join(dir, "game")
	configsSub := "addons/sourcemod/configs"
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(gameDir, configsSub), 0755); err != nil {
		t.Fatal(err)
	}

	// Template defines STEAM_0:0:11 (same account as STEAM_1:0:11).
	file(t, filepath.Join(configDir, "admins_simple.ini"), []byte("\"STEAM_0:0:11\" \"b\"\n"), 0644)
	t.Setenv("SM_ADMINS", "76561197960265772,STEAM_1:0:33") // 76561197960265772 == STEAM_1:0:22

	panelAdmins := []panelAdmin{
		{Steam2: "STEAM_1:0:11", SteamID: "76561197960265750", Flags: "99:z"},
		{Steam2: "STEAM_1:0:22", SteamID: "76561197960265772", Flags: "50:abcdef"},
	}

	configRoot, err := os.OpenRoot(configDir)
	if err != nil {
		t.Fatal(err)
	}
	defer configRoot.Close()
	gameRoot, err := os.OpenRoot(gameDir)
	if err != nil {
		t.Fatal(err)
	}
	defer gameRoot.Close()

	if err := syncAdmins(configRoot, gameRoot, configsSub, panelAdmins...); err != nil {
		t.Fatal(err)
	}

	gotBytes, err := os.ReadFile(filepath.Join(gameDir, configsSub, "admins_simple.ini"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	want := "\"STEAM_0:0:11\" \"b\"\n" +
		"\"STEAM_1:0:22\" \"50:abcdef\" // l4d2-panel: managed admin\n" +
		"\"STEAM_1:0:33\" \"99:z\" // l4d2-panel: generated from SM_ADMINS\n"
	if got != want {
		t.Fatalf("syncAdmins with template:\ngot:\n%s\nwant:\n%s", got, want)
	}

	// Remove template, remove STEAM_1:0:22 from panelAdmins, change SM_ADMINS -> old managed lines stripped.
	if err := os.Remove(filepath.Join(configDir, "admins_simple.ini")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SM_ADMINS", "STEAM_1:0:44")
	if err := syncAdmins(configRoot, gameRoot, configsSub); err != nil {
		t.Fatal(err)
	}
	gotBytes, err = os.ReadFile(filepath.Join(gameDir, configsSub, "admins_simple.ini"))
	if err != nil {
		t.Fatal(err)
	}
	got = string(gotBytes)
	want = "\"STEAM_0:0:11\" \"b\"\n" +
		"\"STEAM_1:0:44\" \"99:z\" // l4d2-panel: generated from SM_ADMINS\n"
	if got != want {
		t.Fatalf("syncAdmins without template:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestBridgePlayerSteam64AndTimeout(t *testing.T) {
	b := newCommandsBridge()
	b.timeout = 5 * time.Second
	nonce := "0123456789abcdef0123456789abcdef"
	done := make(chan struct{})
	req := &pendingRequest[PlayerInfo]{doneChan: done, items: []PlayerInfo{}}
	b.pendingPly[nonce] = req

	b.receive("[L4D2PLY/1] " + nonce + " start")
	b.receive("[L4D2PLY/1] " + nonce + " item 2 2 1 100 0 4e69636b")                 // 9 fields (legacy)
	b.receive("[L4D2PLY/1] " + nonce + " item 3 2 1 100 0 416461 76561197960265750") // 10 fields human
	b.receive("[L4D2PLY/1] " + nonce + " item 4 3 1 50 1 5a6f6d626965 -")            // 10 fields bot
	b.receive("[L4D2PLY/1] " + nonce + " done 3")
	<-done

	if len(req.items) != 3 {
		t.Fatalf("expected 3 players, got %d", len(req.items))
	}
	if req.items[0].SteamID != "" || req.items[0].Steam2 != "" {
		t.Fatalf("expected empty steam IDs for 9-field item, got %+v", req.items[0])
	}
	if req.items[1].SteamID != "76561197960265750" || req.items[1].Steam2 != "STEAM_1:0:11" {
		t.Fatalf("unexpected steam IDs for 10-field human: %+v", req.items[1])
	}
	if req.items[2].SteamID != "" || req.items[2].Steam2 != "" || !req.items[2].Bot {
		t.Fatalf("unexpected bot item: %+v", req.items[2])
	}

	// Verify fetchPlayersTimeout does not mutate b.timeout.
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rPipe.Close()
	defer wPipe.Close()
	child := &gameProcess{console: wPipe, consoleFD: int(wPipe.Fd()), done: make(chan struct{}), commands: b}
	s := &supervisor{state: "running", child: child}

	start := time.Now()
	_, err = s.getPlayersTimeout(25 * time.Millisecond)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("getPlayersTimeout took too long: %v", elapsed)
	}
	if b.timeout != 5*time.Second {
		t.Fatalf("b.timeout mutated to %v", b.timeout)
	}
}

func TestAdminsHTTPEndpoints(t *testing.T) {
	// 1. 503 when stats is nil
	pNoStats := &panel{game: &supervisor{state: "stopped"}, operation: make(chan struct{}, 1), ctx: t.Context()}
	hNoStats := pNoStats.handler(newBasicAuth("secret"))
	r := httptest.NewRequest(http.MethodGet, "/api/admins", nil)
	r.Host = "localhost"
	r.SetBasicAuth("admin", "secret")
	w := httptest.NewRecorder()
	hNoStats.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when stats is nil, got %d", w.Code)
	}

	// 2. Setup full panel with SQLite, config dir, game dir, SM_ADMINS
	dir := t.TempDir()
	stats, err := openStats(filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()

	stats.offer("[L4D2STATS/2] seen 1 76561197960265750 426f62") // Bob -> STEAM_1:0:11
	stats.offer("[L4D2STATS/2] seen 1 76561197960265772 416461") // Ada -> STEAM_1:0:22
	// Wait briefly for batch flush.
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		h, err := stats.playerHistory(t.Context())
		if err == nil && len(h) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stats batch did not flush")
		}
	}

	gameDir := filepath.Join(dir, "left4dead2")
	configDir := filepath.Join(dir, "config")
	configsSub := filepath.Join(gameDir, "addons/sourcemod/configs")
	if err := os.MkdirAll(configsSub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	// Comment-only template should yield has_template_override: false.
	file(t, filepath.Join(configDir, "admins_simple.ini"), []byte("// comments only\n"), 0644)
	t.Setenv("SM_ADMINS", "STEAM_1:0:22")

	command := filepath.Join(dir, "game")
	inputLog := filepath.Join(dir, "stdin.log")
	script := fmt.Sprintf(`#!/bin/sh
printf 'online\n'
while IFS= read -r line; do
  printf '%%s\n' "$line" >> %q
  case "$line" in
  quit) exit 0 ;;
  sm_panel_players\ *)
    nonce="${line#sm_panel_players }"
    printf '[L4D2PLY/1] %%s start\n' "$nonce"
    printf '[L4D2PLY/1] %%s item 2 2 1 100 0 436861726c6965 76561197960265794\n' "$nonce"
    printf '[L4D2PLY/1] %%s item 3 2 1 100 1 426f74 -\n' "$nonce"
    printf '[L4D2PLY/1] %%s done 2\n' "$nonce"
    ;;
  *)
    printf '%%s\n' "$line"
    ;;
  esac
done
`, inputLog)
	file(t, command, []byte(script), 0700)

	launch := launchConfig{
		serverDir: dir,
		gameDir:   gameDir,
		modsDir:   filepath.Join(dir, "mods"),
		configDir: configDir,
		binary:    command,
	}
	sup := newSupervisor(launch, stats)
	t.Cleanup(func() { _ = sup.stop(false) })
	p := &panel{game: sup, stats: stats, gameDir: gameDir, modsDir: launch.modsDir, operation: make(chan struct{}, 1), ctx: t.Context()}
	handler := p.handler(newBasicAuth("secret"))

	req := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// GET while stopped
	w = req(http.MethodGet, "/api/admins", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/admins stopped: %d: %s", w.Code, w.Body.String())
	}
	var status adminsStatusResponse
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.ServerRunning || status.PlayersAvailable || status.HasTemplateOverride {
		t.Fatalf("unexpected stopped flags: %+v", status)
	}
	if len(status.History) != 2 {
		t.Fatalf("expected 2 history players, got %+v", status.History)
	}
	if len(status.Admins) != 1 || status.Admins[0].Source != "env" || status.Admins[0].Steam2 != "STEAM_1:0:22" || status.Admins[0].Name != "Ada" || status.Admins[0].Editable {
		t.Fatalf("unexpected env admin with enriched name: %+v", status.Admins)
	}

	// Invalid POST inputs -> 400
	for _, body := range []string{
		`{"action":"upsert","identity":"not-a-steam-id","flags":"99:z"}`,
		`{"action":"upsert","identity":"STEAM_1:0:11","flags":"bad!"}`,
		`{"action":"upsert","identity":"STEAM_1:0:11","flags":"99:u"}`,
		`{"action":"remove","identity":"BOT"}`,
		`{"action":"nope","identity":"STEAM_1:0:11"}`,
	} {
		w = req(http.MethodPost, "/api/admins", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("POST %s: got %d, want 400: %s", body, w.Code, w.Body.String())
		}
	}

	// Upsert while stopped (empty flags defaults to 99:z, name enriched or sanitized)
	w = req(http.MethodPost, "/api/admins", `{"action":"upsert","identity":"76561197960265750","name":"","flags":""}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST upsert stopped: %d: %s", w.Code, w.Body.String())
	}
	var mutResp adminsMutateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &mutResp); err != nil {
		t.Fatal(err)
	}
	if mutResp.AppliedLive {
		t.Fatalf("expected applied_live false while stopped")
	}
	if len(mutResp.Admins) != 2 || mutResp.Admins[0].Source != "panel" || !mutResp.Admins[0].Editable || mutResp.Admins[0].Flags != "99:z" || mutResp.Admins[0].Name != "Bob" {
		t.Fatalf("unexpected admins after stopped upsert: %+v", mutResp.Admins)
	}

	iniData, err := os.ReadFile(filepath.Join(configsSub, "admins_simple.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(iniData), `"STEAM_1:0:11" "99:z"`+panelAdminMarker) {
		t.Fatalf("admins_simple.ini missing panel admin: %s", string(iniData))
	}

	// Start server and verify live sync, online players, and sm_reloadadmins
	completeGameSetup(t, stats.db)
	if err := sup.start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); !slices.Contains(sup.logs.snapshot(), "online"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("mock game did not become online: %q", sup.logs.snapshot())
		}
	}

	// Add an online player (Charlie -> 76561197960265794 -> STEAM_1:0:33) via POST while running
	w = req(http.MethodPost, "/api/admins", `{"action":"upsert","identity":"[U:1:66]","name":"Charlie\n","flags":"50:abcdef"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST upsert running: %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &mutResp); err != nil {
		t.Fatal(err)
	}
	if !mutResp.AppliedLive || !mutResp.ServerRunning || !mutResp.PlayersAvailable {
		t.Fatalf("expected live apply and online players, got %+v", mutResp)
	}
	if len(mutResp.Online) != 1 || mutResp.Online[0].Name != "Charlie" || mutResp.Online[0].Steam2 != "STEAM_1:0:33" || mutResp.Online[0].Bot {
		t.Fatalf("expected 1 filtered human online player, got %+v", mutResp.Online)
	}

	// Wait briefly for mock script to write sm_reloadadmins to stdin.log
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(inputLog)
		if strings.Contains(string(raw), "sm_reloadadmins\n") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sm_reloadadmins not sent to PTY, got %q", string(raw))
		}
	}

	// Verify reloadAdmins does not conflict with active feedback
	sup.feedbackMu.Lock()
	sup.feedback = &commandFeedback{command: "sm_slap", echo: make(chan struct{}, 1)}
	sup.feedbackMu.Unlock()
	if !sup.reloadAdmins() {
		t.Fatal("reloadAdmins failed while feedback active")
	}
	sup.feedbackMu.Lock()
	sup.feedback = nil
	sup.feedbackMu.Unlock()

	// Remove admin while running
	w = req(http.MethodPost, "/api/admins", `{"action":"remove","identity":"STEAM_0:0:33"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST remove running: %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &mutResp); err != nil {
		t.Fatal(err)
	}
	for _, a := range mutResp.Admins {
		if a.Steam2 == "STEAM_1:0:33" {
			t.Fatalf("STEAM_1:0:33 should have been removed: %+v", mutResp.Admins)
		}
	}

	// Active entry in config/admins_simple.ini sets has_template_override: true and shadows panel admin
	file(t, filepath.Join(configDir, "admins_simple.ini"), []byte("\"STEAM_1:0:11\" \"b\"\n"), 0644)
	w = req(http.MethodGet, "/api/admins", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET with template override: %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status.HasTemplateOverride {
		t.Fatal("expected has_template_override true")
	}
	var foundFile bool
	for _, a := range status.Admins {
		if a.Steam2 == "STEAM_1:0:11" {
			if a.Source != "file" || a.Editable || a.Flags != "b" || a.Name != "Bob" {
				t.Fatalf("expected file entry to shadow panel entry with enriched name, got %+v", a)
			}
			foundFile = true
		}
	}
	if !foundFile {
		t.Fatalf("expected STEAM_1:0:11 file entry in %+v", status.Admins)
	}

	// 409 Conflict when upserting a SteamID defined in config/admins_simple.ini, while remove still succeeds
	w = req(http.MethodPost, "/api/admins", `{"action":"upsert","identity":"STEAM_1:0:11","flags":"99:z"}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for overridden SteamID, got %d: %s", w.Code, w.Body.String())
	}
	w = req(http.MethodPost, "/api/admins", `{"action":"remove","identity":"STEAM_1:0:11"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK removing shadowed panel entry, got %d: %s", w.Code, w.Body.String())
	}

	// applied_live is false when addons/sourcemod/configs is absent on a running server
	if err := os.RemoveAll(configsSub); err != nil {
		t.Fatal(err)
	}
	w = req(http.MethodPost, "/api/admins", `{"action":"upsert","identity":"STEAM_1:0:44","name":"Dan","flags":"99:z"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST upsert without configs dir: %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &mutResp); err != nil {
		t.Fatal(err)
	}
	if mutResp.AppliedLive || !mutResp.ServerRunning {
		t.Fatalf("expected applied_live false when configs dir absent on running server, got %+v", mutResp)
	}
}
