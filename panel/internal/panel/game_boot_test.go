package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestGameBootSubprocess(t *testing.T) {
	if os.Getenv("PANEL_TEST_BOOT") != "1" {
		return
	}
	if err := Run(); err != nil {
		t.Fatal(err)
	}
}
func TestGameBootAutostart(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		configured, autostart, want bool
	}{{"fresh", false, true, false}, {"configured-on", true, true, true}, {"configured-off", true, false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dbpath := filepath.Join(root, "db")
			binary := filepath.Join(root, "srcds")
			if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > fixture-argv\necho ready\nwhile IFS= read -r line; do [ \"$line\" != quit ] || exit 0; done\n"), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.configured {
				store, err := openStats(dbpath)
				if err != nil {
					t.Fatal(err)
				}
				completeGameSetup(t, store.db)
				if err = store.close(); err != nil {
					t.Fatal(err)
				}
			}
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := l.Addr().String()
			l.Close()
			settings := map[string]string{"PANEL_TEST_BOOT": "1", "PANEL_ADDR": addr, "PANEL_PASSWORD": "fixture", "PANEL_GAME_AUTOSTART": fmt.Sprint(tc.autostart), "SERVER_DIR": root, "GAME_DIR": filepath.Join(root, "game"), "MODS_DIR": filepath.Join(root, "mods"), "CONFIG_DIR": filepath.Join(root, "cfg"), "SRCDS_BIN": binary, "STATS_DB_PATH": dbpath, "L4D2_HOSTNAME": "Boot fixture", "L4D2_HOSTNAME_FORWARDED": "1", "EXTRA_ARGS": ""}
			cmd := exec.Command(os.Args[0], "-test.run=^TestGameBootSubprocess$")
			for _, entry := range os.Environ() {
				key, _, _ := strings.Cut(entry, "=")
				if _, ok := settings[key]; !ok && !strings.HasPrefix(key, "PANEL_OIDC_") {
					cmd.Env = append(cmd.Env, entry)
				}
			}
			for key, value := range settings {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			var output bytes.Buffer
			cmd.Stdout = &output
			cmd.Stderr = &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Signal(syscall.SIGTERM); _ = cmd.Wait() }()
			client := http.Client{Timeout: time.Second}
			deadline := time.Now().Add(10 * time.Second)
			get := func(path string) (*http.Response, error) {
				req, _ := http.NewRequest("GET", "http://"+addr+path, nil)
				req.SetBasicAuth("admin", "fixture")
				return client.Do(req)
			}
			for {
				response, e := get("/api/setup")
				if e == nil {
					var result struct {
						Complete bool `json:"complete"`
					}
					e = json.NewDecoder(response.Body).Decode(&result)
					response.Body.Close()
					if e == nil && result.Complete == tc.configured {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatalf("panel did not become ready: %s", output.String())
				}
				time.Sleep(20 * time.Millisecond)
			}
			if tc.want {
				for {
					if _, err := os.Stat(filepath.Join(root, "fixture-argv")); err == nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("game did not autostart: %s", output.String())
					}
					time.Sleep(20 * time.Millisecond)
				}
			} else {
				time.Sleep(250 * time.Millisecond)
				if _, err := os.Stat(filepath.Join(root, "fixture-argv")); err == nil {
					t.Fatal("game started unexpectedly")
				}
			}
			response, err := get("/api/status")
			if err != nil {
				t.Fatal(err)
			}
			var status gameStatus
			err = json.NewDecoder(response.Body).Decode(&status)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if (status.State == "running") != tc.want {
				t.Fatalf("status: %+v", status)
			}
		})
	}
}
