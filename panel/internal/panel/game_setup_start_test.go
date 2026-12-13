package panel

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGameSetupStart(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "start", true: "retry"}[missing], func(t *testing.T) {
			root := t.TempDir()
			binary := filepath.Join(root, "srcds")
			if err := os.WriteFile(binary, []byte("#!/bin/sh\necho ready\nwhile IFS= read -r line; do [ \"$line\" != quit ] || exit 0; done\n"), 0700); err != nil {
				t.Fatal(err)
			}
			store, err := openStats(filepath.Join(root, "db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.close()
			launch := launchConfig{serverDir: root, gameDir: filepath.Join(root, "game"), modsDir: filepath.Join(root, "mods"), configDir: filepath.Join(root, "cfg"), binary: binary, bindIP: "0.0.0.0", port: "27015"}
			if missing {
				launch.binary = filepath.Join(root, "missing")
			}
			game := newSupervisor(launch, store)
			defer game.stop(false)
			p := &panel{stats: store, game: game, ctx: t.Context(), operation: make(chan struct{}, 1)}
			h := p.handler(newBasicAuth("secret"))
			request := func(path, body string) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequest("POST", "http://localhost/api/"+path, strings.NewReader(body))
				r.SetBasicAuth("admin", "secret")
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			w := request("setup", `{"values":{},"start":true}`)
			var reply struct {
				Complete   bool   `json:"complete"`
				Started    bool   `json:"started"`
				StartError string `json:"start_error"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || !reply.Complete {
				t.Fatalf("setup: %d %s", w.Code, w.Body.String())
			}
			if missing {
				if reply.Started || reply.StartError == "" {
					t.Fatal(reply)
				}
				game.launch.binary = binary
				w = request("server", `{"action":"start"}`)
				if w.Code != 204 {
					t.Fatalf("retry: %d %s", w.Code, w.Body.String())
				}
			} else if !reply.Started || reply.StartError != "" {
				t.Fatal(reply)
			}
			status, _ := game.status()
			if status.State != "running" || status.PID == 0 {
				t.Fatal(status)
			}
		})
	}
}
