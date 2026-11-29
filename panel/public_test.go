package main

import (
	"bytes"
	"encoding/json"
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
	h := p.handler("secret")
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
	for _, path := range []string{"/api/status", "/api/rankings", "/api/public-settings", "/index.html"} {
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
	noPassword := p.handler("")
	r = httptest.NewRequest(http.MethodGet, "http://panel.example/api/status", nil)
	w = httptest.NewRecorder()
	noPassword.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("removed password: %d", w.Code)
	}
	for _, path := range []string{"/api/status", "/api/rankings", "/api/public-settings", "/index.html"} {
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
	args, err := supervisor.publicMOTDArgs()
	if err != nil || len(args) != 2 || args[0] != "+motdfile" {
		t.Fatalf("args: %v %v", args, err)
	}
	generated, err := os.ReadFile(filepath.Join(dir, args[1]))
	if err != nil || string(generated) != "https://scores.example:8443/\n" {
		t.Fatalf("generated: %q %v", generated, err)
	}
	settings.MOTDHTTPHost = "motd.example:8080"
	data, _ = json.Marshal(settings)
	if _, err = stats.db.Exec(`UPDATE public_settings SET settings=? WHERE id=1`, string(data)); err != nil {
		t.Fatal(err)
	}
	if _, err = supervisor.publicMOTDArgs(); err != nil {
		t.Fatal(err)
	}
	generated, err = os.ReadFile(filepath.Join(dir, args[1]))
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
