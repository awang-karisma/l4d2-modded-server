package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicLeaderboardRouting(t *testing.T) {
	stats, err := openStats(filepath.Join(t.TempDir(), "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	p := &panel{stats: stats, game: &supervisor{state: "stopped"}, ctx: t.Context()}
	h := p.handler(newBasicAuth("secret"))
	request := func(host, path, method string, body []byte, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+host+path, bytes.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		if auth {
			r.SetBasicAuth("admin", "secret")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	settings := publicSettings{Enabled: true, PanelHost: "panel.example", PublicHost: "scores.example", Scheme: "https", MOTDHTTPHost: "motd.example"}
	body, _ := json.Marshal(settings)
	if w := request("panel.example", "/api/public-settings", http.MethodPost, body, true); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if _, err = stats.db.Exec(`INSERT INTO players(steam_id,name,points,common_kills,special_kills,headshots,revives,campaigns) VALUES(1,'<script>',10,1,2,3,4,5)`); err != nil {
		t.Fatal(err)
	}
	if w := request("scores.example", "/", http.MethodGet, nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "&lt;script&gt;") || strings.Contains(w.Body.String(), "<script>") {
		t.Fatalf("public: %d %s", w.Code, w.Body.String())
	}
	if w := request("motd.example", "/", http.MethodGet, nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "&lt;script&gt;") {
		t.Fatalf("MOTD public: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/status", "/api/rankings", "/api/public-settings", "/api/auth", "/auth/login", "/auth/callback", "/index.html"} {
		if w := request("motd.example", path, http.MethodGet, nil, true); w.Code != 404 {
			t.Fatalf("MOTD host exposed %s: %d", path, w.Code)
		}
	}
	settings.MOTDHTTPHost = "PANEL.EXAMPLE"
	body, _ = json.Marshal(settings)
	if w := request("panel.example", "/api/public-settings", http.MethodPost, body, true); w.Code != 400 {
		t.Fatalf("panel/MOTD host collision: %d", w.Code)
	}
	settings.MOTDHTTPHost = "motd.example"
	r := httptest.NewRequest(http.MethodGet, "http://panel.example/api/status", nil)
	r.Header.Set("X-Forwarded-Host", "scores.example")
	r.Header.Set("Forwarded", "host=scores.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("forwarded host bypass: %d", w.Code)
	}
	fallbackAuth, generatedPassword, err := loadPanelAuth(func(string) string { return "" }, nil)
	if err != nil || generatedPassword == "" {
		t.Fatalf("loadPanelAuth fallback: %v", err)
	}
	fallbackHandler := p.handler(fallbackAuth)
	r = httptest.NewRequest(http.MethodGet, "http://panel.example/api/status", nil)
	w = httptest.NewRecorder()
	fallbackHandler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("fallback unauthenticated: %d", w.Code)
	}
	r = httptest.NewRequest(http.MethodGet, "http://panel.example/api/status", nil)
	r.SetBasicAuth("admin", generatedPassword)
	w = httptest.NewRecorder()
	fallbackHandler.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("fallback authenticated: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/status", "/api/rankings", "/api/public-settings", "/api/auth", "/auth/login", "/auth/callback", "/index.html"} {
		if w := request("scores.example", path, http.MethodGet, nil, false); w.Code != 404 {
			t.Fatalf("public %s: %d", path, w.Code)
		}
	}
	if w := request("panel.example", "/api/status", http.MethodGet, nil, false); w.Code != 401 {
		t.Fatalf("panel auth: %d", w.Code)
	}
	if w := request("elsewhere.example", "/", http.MethodGet, nil, true); w.Code != 404 {
		t.Fatalf("unknown host: %d", w.Code)
	}
	if w := request("scores.example:80", "/", http.MethodGet, nil, false); w.Code != 404 {
		t.Fatalf("unexpected port: %d", w.Code)
	}
	settings.PanelHost = "other.example"
	body, _ = json.Marshal(settings)
	if w := request("panel.example", "/api/public-settings", http.MethodPost, body, true); w.Code != 400 {
		t.Fatalf("lockout guard: %d", w.Code)
	}
	settings.Enabled = false
	settings.PanelHost = "panel.example"
	body, _ = json.Marshal(settings)
	if w := request("panel.example", "/api/public-settings", http.MethodPost, body, true); w.Code != 200 {
		t.Fatalf("disable: %d", w.Code)
	}
	if w := request("scores.example", "/", http.MethodGet, nil, false); w.Code != 401 {
		t.Fatalf("disabled: %d", w.Code)
	}
}

func TestPublicFriendlyFireStatistics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "friendly-fire.db")
	stats, err := openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	// A historical lifetime total is not associated with a recorded map run.
	if _, err := stats.db.Exec(`INSERT INTO players(steam_id, name, points, common_kills, special_kills, headshots, revives, campaigns, ff_damage) VALUES (76561198000000001, 'Alice', 5, 0, 0, 0, 0, 0, 7)`); err != nil {
		t.Fatal(err)
	}
	stats.offer("[L4D2STATS/2] mapstart 1 63316d315f686f74656c") // c1m1_hotel
	stats.offer("[L4D2STATS/2] flush 1 76561198000000001 416c696365 0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,10,0,0")
	stats.offer("[L4D2STATS/2] flush 1 76561198000000001 416c696365 0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,3,0,0")
	stats.offer("[L4D2STATS/2] mapstart 2 63316d325f73747265657473") // c1m2_streets
	stats.offer("[L4D2STATS/2] flush 2 76561198000000001 416c696365 1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,8,0,0")
	stats.offer("[L4D2STATS/2] mapstart 3 63326d315f68696768776179") // c2m1_highway
	stats.offer("[L4D2STATS/2] flush 3 76561198000000001 416c696365 0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,5,0,0")
	if err := stats.close(); err != nil {
		t.Fatal(err)
	}
	stats, err = openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	var campaignID, gameID int64
	if err := stats.db.QueryRow(`SELECT campaign_id FROM campaign_maps WHERE map_name = 'c1m1_hotel'`).Scan(&campaignID); err != nil {
		t.Fatal(err)
	}
	if err := stats.db.QueryRow(`SELECT id FROM game_sessions WHERE map_name = 'c1m1_hotel'`).Scan(&gameID); err != nil {
		t.Fatal(err)
	}
	p := &panel{stats: stats, game: &supervisor{state: "stopped"}, ctx: t.Context()}
	h := p.handler(newBasicAuth("secret"))
	settings, err := json.Marshal(publicSettings{Enabled: true, PanelHost: "panel.example", PublicHost: "scores.example", Scheme: "https"})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://panel.example/api/public-settings", bytes.NewReader(settings))
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("admin", "secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		path           string
		points, damage int
	}{
		{"/", 6, 33},
		{fmt.Sprintf("/?campaign=%d", campaignID), 1, 21},
		{"/?map=c1m1_hotel", 0, 13},
		{"/?map=c2m1_highway", 0, 5},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://scores.example"+tc.path, nil))
			body := w.Body.String()
			for _, want := range []string{`<th scope="col">Friendly fire damage</th>`, fmt.Sprintf(`<td data-label="Friendly fire damage">%d</td>`, tc.damage), fmt.Sprintf(`<td data-label="Points">%d</td>`, tc.points), "Alice"} {
				if w.Code != http.StatusOK || !strings.Contains(body, want) {
					t.Errorf("%s: status %d, missing %q in %s", tc.path, w.Code, want, body)
				}
			}
		})
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://scores.example/history/%d", gameID), nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Friendly fire damage: 13") || !strings.Contains(w.Body.String(), "Points: 0") {
		t.Fatalf("game detail: %d %s", w.Code, w.Body.String())
	}
}

func TestPublicGameHistory(t *testing.T) {
	stats, err := openStats(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	p := &panel{stats: stats, game: &supervisor{state: "stopped"}, ctx: t.Context()}
	h := p.handler(newBasicAuth("secret"))
	request := func(host, path, method string, body []byte, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+host+path, bytes.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		if auth {
			r.SetBasicAuth("admin", "secret")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	settings := publicSettings{Enabled: true, PanelHost: "panel.example", PublicHost: "scores.example", Scheme: "https", MOTDHTTPHost: "motd.example"}
	body, _ := json.Marshal(settings)
	if w := request("panel.example", "/api/public-settings", http.MethodPost, body, true); w.Code != 200 {
		t.Fatalf("settings: %d %s", w.Code, w.Body.String())
	}
	for _, host := range []string{"scores.example", "motd.example"} {
		if w := request(host, "/", http.MethodGet, nil, false); !strings.Contains(w.Body.String(), `href="/history"`) {
			t.Fatalf("leaderboard link missing on %s", host)
		}
		if w := request(host, "/history", http.MethodGet, nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "No games recorded yet.") {
			t.Fatalf("empty history: %d %s", w.Code, w.Body.String())
		}
		if w := request(host, "/history?page=0", http.MethodGet, nil, false); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid page: %d", w.Code)
		}
		if w := request(host, "/history?page=999999", http.MethodGet, nil, false); w.Code != http.StatusNotFound {
			t.Fatalf("out-of-range page: %d", w.Code)
		}
	}
	for id := 1; id <= historyPageSize+1; id++ {
		var endedAt any
		if id == 1 {
			endedAt = 1700000001 + 125 // 2m 5s exact
		}
		if _, err := stats.db.Exec(`INSERT INTO game_sessions(id, map_name, started_at, ended_at) VALUES (?, 'test_map', ?, ?)`, id, 1700000000+id, endedAt); err != nil {
			t.Fatal(err)
		}
		psEnded := 1700000000 + id
		if id == 2 {
			psEnded += 90 // ~1m 30s inferred from player activity
		}
		if _, err := stats.db.Exec(`INSERT INTO player_sessions(game_session_id, steam_id, name, map_name, started_at, ended_at, points, common_kills, special_kills, headshots, revives, finales, smoker_kills, boomer_kills, hunter_kills, spitter_kills, jockey_kills, charger_kills, tank_kills, witch_kills, medkits, pills, adrenaline, defibs, incaps, deaths, ff_damage) VALUES (?, ?, '<Player>', 'test_map', 1700000000, ?, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31)`, id, id, psEnded); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := stats.db.Exec(`INSERT INTO player_sessions(game_session_id, steam_id, name, map_name, started_at, ended_at) VALUES (1, 999, 'Second player', 'test_map', 1700000000, 1700000001)`); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"scores.example", "motd.example"} {
		for _, path := range []string{"/", "/history", "/history?page=2", "/history/1?page=2"} {
			if w := request(host, path, http.MethodGet, nil, false); w.Code != 200 {
				t.Fatalf("%s %s: %d %s", host, path, w.Code, w.Body.String())
			}
			if w := request(host, path, http.MethodHead, nil, false); w.Code != 200 || w.Body.Len() != 0 {
				t.Fatalf("HEAD %s %s: %d %q", host, path, w.Code, w.Body.String())
			}
			if w := request(host, path, http.MethodPost, nil, false); w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("POST %s %s: %d", host, path, w.Code)
			}
		}
		first := request(host, "/history", http.MethodGet, nil, false).Body.String()
		if !strings.Contains(first, fmt.Sprintf(`href="/history/%d"`, historyPageSize+1)) || strings.Contains(first, `href="/history/1"`) || !strings.Contains(first, `href="/history?page=2"`) || !strings.Contains(first, "1 player</p>") {
			t.Fatalf("first page: %s", first)
		}
		if !strings.Contains(first, fmt.Sprintf("Game #%d", historyPageSize+1)) || !strings.Contains(first, fmt.Sprintf("Game #%d", historyPageSize)) {
			t.Fatalf("game identifiers missing: %s", first)
		}
		second := request(host, "/history?page=2", http.MethodGet, nil, false).Body.String()
		if !strings.Contains(second, `href="/history/1?page=2"`) || !strings.Contains(second, `href="/history"`) || strings.Contains(second, `>Next</a>`) {
			t.Fatalf("second page: %s", second)
		}
		detail := request(host, "/history/1?page=2", http.MethodGet, nil, false).Body.String()
		if !strings.Contains(detail, "Game #1") {
			t.Fatalf("detail game identifier missing: %s", detail)
		}
		for _, want := range []string{"&lt;Player&gt;", "Second player", "2 players", "UTC", `href="/history?page=2"`, "Points: 11", "Common: 12", "Special total: 13", "Headshots: 14", "Revives: 15", "Finales: 16", "Smoker: 17", "Boomer: 18", "Hunter: 19", "Spitter: 20", "Jockey: 21", "Charger: 22", "Tank: 23", "Witch: 24", "Medkits: 25", "Pills: 26", "Adrenaline: 27", "Defibrillators: 28", "Incapacitations: 29", "Deaths: 30", "Friendly fire damage: 31"} {
			if !strings.Contains(detail, want) {
				t.Errorf("%s detail missing %q", host, want)
			}
		}
		if !strings.Contains(detail, "2m 5s") || strings.Contains(detail, "last activity") {
			t.Errorf("%s detail exact duration missing/misformatted: %s", host, detail)
		}
		if !strings.Contains(second, "2m 5s") || !strings.Contains(first, "~1m 30s (last activity)") || !strings.Contains(first, "Duration unknown") {
			t.Errorf("%s duration states missing: page1=%s page2=%s", host, first, second)
		}
		inferredDetail := request(host, "/history/2?page=2", http.MethodGet, nil, false).Body.String()
		if !strings.Contains(inferredDetail, "~1m 30s (last activity)") {
			t.Errorf("%s inferred detail missing: %s", host, inferredDetail)
		}
		unknownDetail := request(host, "/history/3?page=2", http.MethodGet, nil, false).Body.String()
		if !strings.Contains(unknownDetail, "Duration unknown") {
			t.Errorf("%s unknown detail missing: %s", host, unknownDetail)
		}
		for _, path := range []string{"/history/999", "/history/1/extra", "/history/", "/api/status"} {
			if w := request(host, path, http.MethodGet, nil, false); w.Code != http.StatusNotFound {
				t.Errorf("%s %s: %d", host, path, w.Code)
			}
		}
	}
	if w := request("panel.example", "/history", http.MethodGet, nil, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("admin isolation: %d", w.Code)
	}
}

func TestPublicMOTDPreservesOriginal(t *testing.T) {
	dir := t.TempDir()
	stats, err := openStats(filepath.Join(dir, "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	original := filepath.Join(dir, "motd.txt")
	if err = os.WriteFile(original, []byte("custom"), 0644); err != nil {
		t.Fatal(err)
	}
	settings := publicSettings{Enabled: true, PanelHost: "panel.example", PublicHost: "scores.example:8443", Scheme: "https"}
	data, _ := json.Marshal(settings)
	if _, err = stats.db.Exec(`INSERT INTO public_settings VALUES(1,?)`, string(data)); err != nil {
		t.Fatal(err)
	}
	supervisor := &supervisor{stats: stats, launch: launchConfig{gameDir: dir}}
	cfg, err := resolveGameConfig(t.Context(), stats.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildGameArgs(supervisor.launch, cfg, settings.Enabled)
	if err != nil || !plan.GeneratedMOTD {
		t.Fatalf("plan: %v %v", plan, err)
	}
	generatedPath := filepath.Join(dir, "l4d2-panel-motd.txt")
	if _, err := os.Stat(generatedPath); !os.IsNotExist(err) {
		t.Fatalf("preview wrote MOTD: %v", err)
	}
	if err := supervisor.writePublicMOTD(settings); err != nil {
		t.Fatal(err)
	}
	generated, err := os.ReadFile(generatedPath)
	if err != nil || string(generated) != "https://scores.example:8443/\n" {
		t.Fatalf("generated: %q %v", generated, err)
	}
	settings.MOTDHTTPHost = "motd.example:8080"
	data, _ = json.Marshal(settings)
	if _, err = stats.db.Exec(`UPDATE public_settings SET settings=? WHERE id=1`, string(data)); err != nil {
		t.Fatal(err)
	}
	if err = supervisor.writePublicMOTD(settings); err != nil {
		t.Fatal(err)
	}
	generated, err = os.ReadFile(generatedPath)
	if err != nil || string(generated) != "http://motd.example:8080/\n" {
		t.Fatalf("HTTP MOTD: %q %v", generated, err)
	}
	if b, err := os.ReadFile(original); err != nil || string(b) != "custom" {
		t.Fatalf("original: %q %v", b, err)
	}
}

func TestLegacyPublicSettingsMOTDURL(t *testing.T) {
	stats, err := openStats(filepath.Join(t.TempDir(), "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	p := &panel{stats: stats}
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			legacy := `{"enabled":true,"panel_host":"panel.example","public_host":"scores.example:8443","scheme":"` + scheme + `"}`
			if _, err := stats.db.Exec(`INSERT INTO public_settings(id,settings) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET settings=excluded.settings`, legacy); err != nil {
				t.Fatal(err)
			}
			settings, err := p.loadPublicSettings()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := settings.motdURL(), scheme+"://scores.example:8443/"; got != want || settings.MOTDHTTPHost != "" {
				t.Fatalf("legacy settings: MOTD URL %q, host %q; want %q and empty host", got, settings.MOTDHTTPHost, want)
			}
		})
	}
}

func TestPublicProxyOrigin(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "http://panel.example/api/public-settings", nil)
	r.Header.Set("Origin", "https://panel.example")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if !sameOrigin(r) {
		t.Fatal("HTTPS proxy same-origin request rejected")
	}
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if sameOrigin(r) {
		t.Fatal("cross-site request accepted")
	}
	r.Header.Del("Sec-Fetch-Site")
	r.Header.Set("X-Forwarded-Proto", "https")
	if sameOrigin(r) {
		t.Fatal("untrusted forwarded scheme accepted")
	}
}
