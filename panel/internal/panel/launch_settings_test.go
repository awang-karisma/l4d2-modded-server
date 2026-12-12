package panel

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaunchArgsPersistence(t *testing.T) {
	t.Setenv("EXTRA_ARGS", "+seed initial")
	path := filepath.Join(t.TempDir(), "stats.db")
	store, err := openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	p := &panel{stats: store, operation: make(chan struct{}, 1)}
	handler := p.handler(newBasicAuth("secret"))
	request := func(method, body string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost/api/launch-args", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if auth {
			r.SetBasicAuth("admin", "secret")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := request(http.MethodGet, "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET: %d", w.Code)
	}
	if w := request(http.MethodGet, "", true); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"extra_args":"+seed initial"}` {
		t.Fatalf("initial GET: %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodPut, `{}`, true); w.Code != http.StatusBadRequest {
		t.Fatalf("missing argument accepted: %d", w.Code)
	}
	if w := request(http.MethodPut, `{"extra_args":""}`, true); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"extra_args":""}` {
		t.Fatalf("save empty: %d %s", w.Code, w.Body.String())
	}
	if err := store.close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXTRA_ARGS", "+seed changed")
	store, err = openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	p.stats = store
	if w := request(http.MethodGet, "", true); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"extra_args":""}` {
		t.Fatalf("reopened GET: %d %s", w.Code, w.Body.String())
	}
}
