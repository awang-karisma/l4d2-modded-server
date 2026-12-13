package panel

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestGameConfigPrecedence(t *testing.T) {
	t.Setenv("L4D2_HOSTNAME", "Env Host")
	t.Setenv("L4D2_HOSTNAME_FORWARDED", "1")
	t.Setenv("EXTRA_ARGS", "-insecure")
	path := filepath.Join(t.TempDir(), "rankings.db")
	store, err := openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.close() }()
	p := &panel{stats: store, operation: make(chan struct{}, 1), ctx: t.Context()}
	p.game = newSupervisor(launchConfig{bindIP: "0.0.0.0", port: "27015"}, store)
	request := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
		r.SetBasicAuth("admin", "secret")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		p.handler(newBasicAuth("secret")).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	read := func(w *httptest.ResponseRecorder) gameConfigResponse {
		t.Helper()
		var v gameConfigResponse
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	cfg := read(request("GET", "config", "", 200))
	if cfg.Values["hostname"] != "Env Host" || cfg.Sources["hostname"] != "environment" || cfg.Values["start_map"] != "c2m1_highway" {
		t.Fatal(cfg)
	}
	preview := read(request("POST", "config/preview", `{"values":{"hostname":"Draft"}}`, 200))
	if preview.Values["hostname"] != "Draft" {
		t.Fatal(preview)
	}
	if cfg = read(request("GET", "config", "", 200)); cfg.Values["hostname"] != "Env Host" {
		t.Fatal(cfg)
	}
	request("POST", "setup", `{"values":{}}`, 200)
	request("POST", "config", `{"values":{"hostname":"Saved","extra_args":""}}`, 200)
	if err = store.close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("L4D2_HOSTNAME", "New Env")
	store, err = openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	p.stats = store
	p.game.stats = store
	cfg = read(request("GET", "config", "", 200))
	if cfg.Values["hostname"] != "Saved" || cfg.Sources["extra_args"] != "database" || strings.Contains(strings.Join(cfg.Launch.NextArgv, " "), "-insecure") {
		t.Fatal(cfg)
	}
	request("POST", "config", `{"values":{"hostname":null,"extra_args":null}}`, 200)
	cfg = read(request("GET", "config", "", 200))
	if cfg.Values["hostname"] != "New Env" || cfg.Sources["hostname"] != "environment" || !strings.Contains(strings.Join(cfg.Launch.NextArgv, " "), "-insecure") {
		t.Fatal(cfg)
	}
	request("POST", "config", `{"values":{"start_map":"-invalid","hostname":"not saved"}}`, 400)
	request("POST", "config/preview", `{"values":{"sv_pure":"1"}}`, 400)
	request("POST", "config", `{"values":{"maxplayers":"0"}}`, 400)
	cfg = read(request("GET", "config", "", 200))
	if cfg.Values["hostname"] != "New Env" || cfg.Values["start_map"] != "c2m1_highway" {
		t.Fatal(cfg)
	}
	t.Setenv("L4D2_HOSTNAME", "")
	cfg = read(request("GET", "config", "", 200))
	if cfg.Values["hostname"] != "" || cfg.Sources["hostname"] != "environment" {
		t.Fatal(cfg)
	}
	t.Setenv("L4D2_HOSTNAME_FORWARDED", "")
	t.Setenv("HOSTNAME", "docker-machine")
	cfg = read(request("GET", "config", "", 200))
	if cfg.Values["hostname"] != "Left 4 Dead 2 Modded Server" || cfg.Sources["hostname"] != "default" {
		t.Fatal(cfg)
	}
}
