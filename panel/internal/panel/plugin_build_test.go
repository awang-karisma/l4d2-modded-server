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

func TestPluginBuildAndInstall(t *testing.T) {
	root := t.TempDir()
	mods := filepath.Join(root, "mods")
	game := filepath.Join(root, "game")
	compiler := filepath.Join(game, "addons/sourcemod/scripting/spcomp64")
	file(t, compiler, []byte(`#!/bin/sh
out=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    -i) shift 2 ;;
    *) src="$1"; shift ;;
  esac
done
if grep -q FAIL "$src"; then echo 'fixture compiler error'; exit 1; fi
printf 'compiled fixture' > "$out"
echo 'fixture compiler success'
`), 0755)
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
		return request(http.MethodPost, "/api/plugin-build/workspace", struct {
			Files []pluginUploadFile `json:"files"`
		}{files}, true)
	}
	if w := request(http.MethodGet, "/api/plugin-build/workspace", nil, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated workspace: %d", w.Code)
	}
	if w := upload(pluginUploadFile{Path: "../escape.sp", Content: []byte("bad")}); w.Code != http.StatusBadRequest {
		t.Fatalf("traversal accepted: %d %s", w.Code, w.Body.String())
	}
	if w := upload(pluginUploadFile{Path: "hello.sp", Content: []byte("source")}, pluginUploadFile{Path: "include/dependency.inc", Content: []byte("include")}); w.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodGet, "/api/plugin-build/file?path=hello.sp", nil, true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"content":"c291cmNl"`) {
		t.Fatalf("read source: %d %s", w.Code, w.Body.String())
	}
	build := func() *httptest.ResponseRecorder {
		return request(http.MethodPost, "/api/plugin-build/compile", map[string]string{"source": "hello.sp"}, true)
	}
	if w := build(); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "fixture compiler success") {
		t.Fatalf("compile: %d %s", w.Code, w.Body.String())
	}
	active := filepath.Join(mods, "sourcemod/plugins/hello.smx")
	if b, err := os.ReadFile(active); err != nil || string(b) != "compiled fixture" {
		t.Fatalf("installed output: %q %v", b, err)
	}
	if !p.pending {
		t.Fatal("compile did not mark restart pending")
	}
	if w := upload(pluginUploadFile{Path: "hello.sp", Content: []byte("FAIL")}); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if w := build(); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "fixture compiler error") {
		t.Fatalf("compile error: %d %s", w.Code, w.Body.String())
	}
	if b, err := os.ReadFile(active); err != nil || string(b) != "compiled fixture" {
		t.Fatalf("failed build changed output: %q %v", b, err)
	}
	if _, err := toggleMod(mods, "smx", "hello.smx", false); err != nil {
		t.Fatal(err)
	}
	if w := upload(pluginUploadFile{Path: "hello.sp", Content: []byte("source")}); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if w := build(); w.Code != http.StatusOK {
		t.Fatalf("recompile disabled plugin: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(active); !os.IsNotExist(err) {
		t.Fatalf("disabled plugin became enabled: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mods, "sourcemod/plugins/disabled/hello.smx")); err != nil {
		t.Fatal(err)
	}
	packageFiles := []pluginUploadFile{{Path: "addons/sourcemod/plugins/package.smx", Content: []byte("smx")}, {Path: "addons/sourcemod/extensions/extra.ext.so", Content: []byte("extension")}, {Path: "addons/sourcemod/gamedata/extra.txt", Content: []byte("data")}, {Path: "cfg/sourcemod/extra.cfg", Content: []byte("cfg")}}
	if w := request(http.MethodPost, "/api/plugin-build/install", struct {
		Files []pluginUploadFile `json:"files"`
	}{packageFiles}, true); w.Code != http.StatusOK {
		t.Fatalf("package: %d %s", w.Code, w.Body.String())
	}
	for _, name := range []string{"sourcemod/plugins/package.smx", "sourcemod/extensions/extra.ext.so", "sourcemod/gamedata/extra.txt", "cfg/sourcemod/extra.cfg"} {
		if _, err := os.Stat(filepath.Join(mods, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := toggleMod(mods, "smx", "package.smx", false); err != nil {
		t.Fatal(err)
	}
	if w := request(http.MethodPost, "/api/plugin-build/install", struct {
		Files []pluginUploadFile `json:"files"`
	}{packageFiles}, true); w.Code != http.StatusOK {
		t.Fatalf("update disabled package: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(mods, "sourcemod/plugins/package.smx")); !os.IsNotExist(err) {
		t.Fatalf("package update enabled disabled plugin: %v", err)
	}
	if w := request(http.MethodPost, "/api/plugin-build/install", struct {
		Files []pluginUploadFile `json:"files"`
	}{[]pluginUploadFile{{Path: "cfg/sourcemod/../../outside", Content: []byte("bad")}}}, true); w.Code != http.StatusBadRequest {
		t.Fatalf("package traversal accepted: %d %s", w.Code, w.Body.String())
	}
	launch := launchConfig{gameDir: game, modsDir: mods, configDir: filepath.Join(root, "config")}
	if err := launch.prepare(&logRing{}); err != nil {
		t.Fatalf("prepare installed package: %v", err)
	}
	for _, name := range []string{"addons/sourcemod/extensions/extra.ext.so", "addons/sourcemod/gamedata/extra.txt", "cfg/sourcemod/extra.cfg"} {
		if _, err := os.Stat(filepath.Join(game, name)); err != nil {
			t.Fatalf("missing deployed %s: %v", name, err)
		}
	}
	if w := request(http.MethodPost, "/api/plugin-build/remove", map[string]string{"name": "hello.smx"}, true); w.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(mods, "sourcemod/plugins/disabled/hello.smx")); !os.IsNotExist(err) {
		t.Fatalf("removed plugin still exists: %v", err)
	}
}

func TestPluginUploadRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	mods := filepath.Join(root, "mods")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(filepath.Join(mods, "sourcemod/scripting"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(mods, "sourcemod/scripting/include")); err != nil {
		t.Fatal(err)
	}
	p := &panel{modsDir: mods, operation: make(chan struct{}, 1)}
	h := p.handler(newBasicAuth("secret"))
	body, _ := json.Marshal(struct {
		Files []pluginUploadFile `json:"files"`
	}{[]pluginUploadFile{{Path: "include/evil.inc", Content: []byte("bad")}}})
	r := httptest.NewRequest(http.MethodPost, "http://localhost/api/plugin-build/workspace", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("admin", "secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code == http.StatusOK {
		t.Fatal("symlink path accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil.inc")); !os.IsNotExist(err) {
		t.Fatalf("wrote outside workspace: %v", err)
	}
}
