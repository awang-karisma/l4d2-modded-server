package panel

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRCONPasswordProvisioning(t *testing.T) {
	for _, password := range []string{"", `secret; sv_cheats 1`} {
		t.Run(map[bool]string{true: "generated", false: "supplied"}[password == ""], func(t *testing.T) {
			t.Setenv("RCON_PASSWORD", password)
			root := t.TempDir()
			stats, err := openStats(filepath.Join(root, "rankings.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer stats.close()
			if err := initConfig(stats.db); err != nil {
				t.Fatal(err)
			}
			binary := filepath.Join(root, "srcds")
			script := `#!/bin/sh
	printf '%s\n' '[L4D2CFG/1] ready startup' '[L4D2CFG/1] ready runtime'
	while read -r cmd nonce op name value; do
	 printf '%s %s %s %s %s\n' "$cmd" "$nonce" "$op" "$name" "$value" >> commands
	 case "$cmd" in
	 quit) exit 0 ;;
	 sm_panel_config) printf '[L4D2CFG/1] %s %s ok %s\n' "$nonce" "$name" "$value" ;;
	 esac
	done
`
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			s := newSupervisor(launchConfig{serverDir: root, gameDir: filepath.Join(root, "game"), modsDir: filepath.Join(root, "mods"), configDir: filepath.Join(root, "config"), binary: binary}, stats)
			if err := s.start(); err != nil {
				t.Fatal(err)
			}
			defer s.stop(false)
			deadline := time.Now().Add(5 * time.Second)
			for {
				data, _ := os.ReadFile(filepath.Join(root, "commands"))
				commands := string(data)
				if strings.Contains(commands, " set rcon_password "+hex.EncodeToString([]byte(s.rconPassword))+"\n") {
					if strings.Contains(commands, "\nrcon_password ") || strings.HasPrefix(commands, "rcon_password ") {
						t.Fatalf("raw password command sent: %q", commands)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("credential not sent through bridge: %q", commands)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestConfigBridgeProcess(t *testing.T) {
	root := t.TempDir()
	dbpath := filepath.Join(root, "rankings.db")
	t.Setenv("HOSTNAME", "initial host")
	t.Setenv("RCON_PASSWORD", "rcon-private-fixture")
	t.Setenv("SV_PASSWORD", "server-private-fixture")
	stats, err := openStats(dbpath)
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	if err = initConfig(stats.db); err != nil {
		t.Fatal(err)
	}
	if err = saveConfig(stats.db, map[string]string{"hostname": "saved host"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSTNAME", "different environment")
	if err = initConfig(stats.db); err != nil {
		t.Fatal(err)
	}
	values, err := configValues(stats.db)
	if err != nil || values["hostname"] != "saved host" {
		t.Fatalf("seed overwrote persisted values: %v %v", values, err)
	}
	binary := filepath.Join(root, "srcds")
	script := `#!/bin/sh
	for fd in 0 1 2; do
	 [ -t "$fd" ] || { printf 'fixture fd %s is not a terminal\n' "$fd" >&2; exit 2; }
	done
	printf '%s\n' '[L4D2CFG/1] ready startup'
	printf '%s\n' '[L4D2CFG/1] ready runtime'
	while read -r cmd nonce op name value; do
	 case "$cmd" in
	 quit) exit 0 ;;
	 fixture_set) eval "v_$nonce=$op" ;;
	 sm_panel_config)
	  if [ "$op" = set ]; then
	   eval "v_$name=$value"
	   case "$name" in rcon_password|sv_password) value=- ;; esac
	  else
	   eval "value=\${v_$name--}"
	  fi
	  printf '[L4D2CFG/1] %s %s ok %s\n' "$nonce" "$name" "$value" ;;
	 esac
	done
`
	if err = os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	launch := launchConfig{serverDir: root, gameDir: filepath.Join(root, "game"), modsDir: filepath.Join(root, "mods"), configDir: filepath.Join(root, "config"), binary: binary, bindIP: "127.0.0.1", port: "27015"}
	s := &supervisor{launch: launch, stats: stats, state: "stopped"}
	if err = s.start(); err != nil {
		t.Fatal(err)
	}
	defer s.stop(false)
	p := &panel{game: s, stats: stats}
	handler := p.handler(newBasicAuth("secret"))
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost/api/config"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		_, child := s.status()
		child.bridge.mu.Lock()
		ready := child.bridge.ready
		child.bridge.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("bridge did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	w := request(http.MethodPost, "/push", "{}")
	if w.Code != 200 {
		t.Fatalf("push: %d %s", w.Code, w.Body.String())
	}
	_, child := s.status()
	if err = child.write("fixture_set hostname 6c69766520686f7374"); err != nil {
		t.Fatal(err)
	}
	w = request(http.MethodPost, "/pull", "{}")
	if w.Code != 200 {
		t.Fatalf("pull: %d %s", w.Code, w.Body.String())
	}

	var response struct {
		Values map[string]string `json:"values"`
		Live   map[string]string `json:"live"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Values["hostname"] != "live host" || response.Live["hostname"] != "live host" {
		t.Fatalf("unexpected pull: %s", w.Body.String())
	}
	values, err = configValues(stats.db)
	if err != nil || values["hostname"] != "live host" {
		t.Fatalf("pull not persisted: %v %v", values, err)
	}
	for _, line := range s.logs.snapshot() {
		if strings.Contains(line, "L4D2CFG") || strings.Contains(line, "private-fixture") || strings.Contains(line, "sm_panel_config") {
			t.Fatalf("bridge or secret leaked to logs: %s", line)
		}
	}
	for _, secret := range []string{"rcon-private-fixture", "server-private-fixture", "rcon_password", "sv_password"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal("secret leaked to API")
		}
	}
}

func TestConfigBridgeStartupApplyWaitsForMapLoad(t *testing.T) {
	root := t.TempDir()
	stats, err := openStats(filepath.Join(root, "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	if err := initConfig(stats.db); err != nil {
		t.Fatal(err)
	}
	if err := saveConfig(stats.db, map[string]string{"hostname": "startup host"}); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "srcds")
	script := `#!/bin/sh
	for fd in 0 1 2; do [ -t "$fd" ] || exit 2; done
	printf '%s\n' '[L4D2CFG/1] ready startup' '[L4D2CFG/1] ready runtime'
	first=1
	while read -r cmd nonce op name value; do
	 case "$cmd" in
	 quit) exit 0 ;;
	 sm_panel_config)
	  if [ "$first" = 1 ]; then sleep 2; first=0; fi
	  printf '%s\n' "$name" >> applied
	  if [ "$op" = set ]; then value=$value; else value=-; fi
	  printf '[L4D2CFG/1] %s %s ok %s\n' "$nonce" "$name" "$value" ;;
	 esac
	done
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s := &supervisor{launch: launchConfig{serverDir: root, gameDir: filepath.Join(root, "game"), modsDir: filepath.Join(root, "mods"), configDir: filepath.Join(root, "config"), binary: binary}, stats: stats, state: "stopped"}
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	defer s.stop(false)
	deadline := time.Now().Add(5 * time.Second)
	sawApplying := false
	for {
		_, child := s.status()
		child.bridge.mu.Lock()
		applying, lastError := child.bridge.applying, child.bridge.lastError
		child.bridge.mu.Unlock()
		if applying > 0 {
			sawApplying = true
		}
		if sawApplying && applying == 0 {
			if lastError != "" {
				t.Fatalf("startup apply failed: %s", lastError)
			}
			applied, err := os.ReadFile(filepath.Join(root, "applied"))
			if err != nil || !strings.Contains(string(applied), "hostname\n") {
				t.Fatalf("startup hostname was not applied: %q, %v", applied, err)
			}
			if !strings.Contains(string(applied), "rcon_password\n") {
				t.Fatalf("startup RCON password was not applied: %q", applied)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("startup apply did not survive delayed console input")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConfigValidation(t *testing.T) {
	for _, value := range []string{"bad\ncommand", "bad\x00value", strings.Repeat("x", 128), string([]byte{0xff})} {
		if validConfigValue(value) {
			t.Fatalf("accepted unsafe value %q", value)
		}
	}
	if !validConfigValue(`quotes " and ; are safe`) {
		t.Fatal("rejected safely encoded string")
	}
	b := &configBridge{pending: map[string]chan configReply{"00000000000000000000000000000001": make(chan configReply, 1)}}
	b.receive("[L4D2CFG/1] 00000000000000000000000000000001 hostname ok zz", nil, nil)
	b.receive("[L4D2CFG/1] 00000000000000000000000000000002 hostname ok 6162", nil, nil)
	if len(b.pending["00000000000000000000000000000001"]) != 0 {
		t.Fatal("accepted malformed or stale response")
	}
	logs := &logRing{}
	out := &console{logs: logs, child: &gameProcess{bridge: &configBridge{}}}
	_, _ = out.Write([]byte(configPrefix + " 00000000000000000000000000000002 hostname ok 736563726574\n"))
	if got := logs.snapshot(); len(got) != 1 || got[0] != "[panel] Config bridge unknown reply metadata" || strings.Contains(got[0], "secret") {
		t.Fatalf("unsafe bridge diagnostic: %q", got)
	}
	logs = &logRing{}
	out = &console{logs: logs, child: &gameProcess{bridge: &configBridge{lateStartupReplies: map[string]time.Time{"00000000000000000000000000000002": time.Now().Add(time.Minute)}}}}
	_, _ = out.Write([]byte(configPrefix + " 00000000000000000000000000000002 hostname ok 736563726574\n"))
	if got := logs.snapshot(); len(got) != 1 || got[0] != "[panel] Config bridge late startup reply" || strings.Contains(got[0], "secret") {
		t.Fatalf("unsafe late startup diagnostic: %q", got)
	}
}

func TestConfigValuesIgnoreStartupOnlySettings(t *testing.T) {
	stats, err := openStats(filepath.Join(t.TempDir(), "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	if err = initConfig(stats.db); err != nil {
		t.Fatal(err)
	}
	if _, err = stats.db.Exec(`INSERT INTO desired_config(name,value) VALUES('sv_pure','1')`); err != nil {
		t.Fatal(err)
	}
	values, err := configValues(stats.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := values["sv_pure"]; exists {
		t.Fatalf("startup-only setting returned as managed configuration: %#v", values)
	}
}
