package panel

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

func TestNativeAddonInstallationAndRemoval(t *testing.T) {
	root := t.TempDir()
	mods, game := filepath.Join(root, "mods"), filepath.Join(root, "game")
	file(t, filepath.Join(game, "addons/metamod/bin/server.so"), []byte("framework"), 0644)
	p := &panel{modsDir: mods, gameDir: game, operation: make(chan struct{}, 1)}
	h := p.handler(newBasicAuth("secret"))
	request := func(method, url string, body any, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "http://localhost"+url, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		if auth {
			r.SetBasicAuth("admin", "secret")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	upload := func(files ...pluginUploadFile) *httptest.ResponseRecorder {
		return request(http.MethodPost, "/api/native-addons", struct {
			Files []pluginUploadFile `json:"files"`
		}{files}, true)
	}
	if w := request(http.MethodGet, "/api/native-addons", nil, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list: %d", w.Code)
	}
	if w := upload(pluginUploadFile{Path: "../escape", Content: []byte("bad")}); w.Code != http.StatusBadRequest {
		t.Fatalf("traversal: %d", w.Code)
	}
	if w := upload(pluginUploadFile{Path: "l4dtoolz/l4dtoolz.so", Content: []byte("library")}, pluginUploadFile{Path: "l4dtoolz.vdf", Content: []byte("descriptor")}, pluginUploadFile{Path: "metamod/bin/server.so", Content: []byte("collision")}); w.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	if !p.pending {
		t.Fatal("installation did not mark restart pending")
	}
	if w := request(http.MethodGet, "/api/native-addons", nil, true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "l4dtoolz.vdf") {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	launch := launchConfig{gameDir: game, modsDir: mods, configDir: filepath.Join(root, "config")}
	if err := launch.prepare(&logRing{}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"l4dtoolz/l4dtoolz.so": "library", "l4dtoolz.vdf": "descriptor", "metamod/bin/server.so": "framework"} {
		got, err := os.ReadFile(filepath.Join(game, "addons", name))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
	for _, name := range []string{"l4dtoolz/l4dtoolz.so", "l4dtoolz.vdf", "metamod/bin/server.so"} {
		if w := request(http.MethodPost, "/api/native-addons/remove", map[string]string{"path": name}, true); w.Code != http.StatusNoContent {
			t.Fatalf("remove %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if err := launch.prepare(&logRing{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(game, "addons/l4dtoolz.vdf")); !os.IsNotExist(err) {
		t.Fatalf("stale managed link: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(game, "addons/metamod/bin/server.so")); err != nil || string(got) != "framework" {
		t.Fatalf("framework removed: %q %v", got, err)
	}
}

func TestNativeAddonRejectsSymlinkPaths(t *testing.T) {
	root := t.TempDir()
	mods := filepath.Join(root, "mods")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(filepath.Join(mods, nativeAddons), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(mods, nativeAddons, "escape")); err != nil {
		t.Fatal(err)
	}
	p := &panel{modsDir: mods, operation: make(chan struct{}, 1)}
	data, _ := json.Marshal(struct {
		Files []pluginUploadFile `json:"files"`
	}{[]pluginUploadFile{{Path: "escape/file.so", Content: []byte("bad")}}})
	r := httptest.NewRequest(http.MethodPost, "/api/native-addons", bytes.NewReader(data))
	r.SetBasicAuth("admin", "secret")
	w := httptest.NewRecorder()
	p.handler(newBasicAuth("secret")).ServeHTTP(w, r)
	if w.Code == http.StatusOK {
		t.Fatal("accepted symlink destination")
	}
	if _, err := os.Stat(filepath.Join(outside, "file.so")); !os.IsNotExist(err) {
		t.Fatalf("wrote outside managed tree: %v", err)
	}
}
