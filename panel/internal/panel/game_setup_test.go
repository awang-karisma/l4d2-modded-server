package panel

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestGameSetupLifecycle(t *testing.T) {
	t.Setenv("L4D2_HOSTNAME", "Env Host")
	store, err := openStats(filepath.Join(t.TempDir(), "setup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	p := &panel{stats: store, game: newSupervisor(launchConfig{binary: "/missing", bindIP: "0.0.0.0", port: "27015"}, store), operation: make(chan struct{}, 1), ctx: t.Context()}
	h := p.handler(newBasicAuth("secret"))
	request := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if auth {
			r.SetBasicAuth("admin", "secret")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	check := func(method, path, body string, auth bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := request(method, path, body, auth)
		if w.Code != status {
			t.Fatalf("%s: got %d want %d: %s", path, w.Code, status, w.Body.String())
		}
		return w
	}
	check("POST", "setup", `{"values":{}}`, false, http.StatusUnauthorized)
	check("POST", "server", `{"action":"start"}`, true, 409)
	check("POST", "server", `{"action":"restart"}`, true, 409)
	check("POST", "setup", `{"values":{"start_map":"-bad","hostname":"partial"}}`, true, 400)
	check("POST", "setup", `{"values":{},"start":null}`, true, 400)
	if w := check("GET", "setup", "", true, 200); !strings.Contains(w.Body.String(), `"complete":false`) {
		t.Fatal(w.Body.String())
	}
	if w := check("GET", "config", "", true, 200); !strings.Contains(w.Body.String(), `Env Host`) || strings.Contains(w.Body.String(), `partial`) {
		t.Fatal(w.Body.String())
	}
	check("POST", "setup", `{"values":{}}`, true, 200)
	check("POST", "setup", `{"values":{}}`, true, 409)
	check("POST", "config", `{"values":{"extra_args":"-port 27017"}}`, true, 409)
	check("POST", "config", `{"values":{"extra_args":"-port 27017"},"confirm_managed_overrides":true}`, true, 200)
	check("POST", "config", `{"values":{"hostname":"runtime only"}}`, true, 200)
	check("POST", "config", `{"values":{},"start":true}`, true, 400)
	check("POST", "config/preview", `{"values":{"sv_pure":"1"}}`, true, 400)
	check("POST", "config", `{"values":{},"confirm_managed_overrides":null}`, true, 400)
	check("POST", "config", `{"values":{"maxplayers":2}}`, true, 400)
	check("POST", "config", `{"values":{"start_map":"c1m1_hotel"},"confirm_managed_overrides":true}`, true, 200)
}
