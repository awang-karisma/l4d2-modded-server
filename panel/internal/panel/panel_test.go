package panel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"l4d2panel/internal/mapfile"
	"l4d2panel/internal/rcon"
)

func TestRequestGuards(t *testing.T) {
	p := &panel{game: &supervisor{state: "stopped"}, ctx: t.Context()}
	for _, test := range []struct {
		name, host, password, supplied, origin, site, media string
		status                                              int
	}{
		{name: "localhost without credentials", host: "localhost:8080", password: "secret", status: 401},
		{name: "literal IPv4 without credentials", host: "127.0.0.1:8080", password: "secret", status: 401},
		{name: "literal IPv6 without credentials", host: "[::1]:8080", password: "secret", status: 401},
		{name: "custom host without credentials", host: "external.example", password: "secret", status: 401},
		{name: "mismatched auth", host: "external.example", password: "secret", supplied: "wrong", status: 401},
		{name: "auth with loopback host", host: "localhost:8080", password: "secret", supplied: "secret", status: 200},
		{name: "auth with custom host", host: "external.example", password: "secret", supplied: "secret", status: 200},
		{name: "wrong origin scheme", host: "localhost:8080", password: "secret", supplied: "secret", origin: "https://localhost:8080", media: "application/json", status: 403},
		{name: "wrong origin port", host: "localhost:8080", password: "secret", supplied: "secret", origin: "http://localhost:8081", media: "application/json", status: 403},
		{name: "cross-site", host: "localhost:8080", password: "secret", supplied: "secret", site: "cross-site", media: "application/json", status: 403},
		{name: "cross-origin same-site", host: "localhost:8080", password: "secret", supplied: "secret", site: "same-site", media: "application/json", status: 403},
		{name: "form mutation", host: "localhost:8080", password: "secret", supplied: "secret", media: "text/plain", status: 415},
		{name: "same origin allowed", host: "localhost:8080", password: "secret", supplied: "secret", origin: "http://localhost:8080", site: "same-origin", media: "application/json", status: 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/status", nil)
			if test.media != "" {
				r = httptest.NewRequest(http.MethodPost, "/api/server", strings.NewReader(`{"action":"invalid"}`))
				r.Header.Set("Content-Type", test.media)
			}
			r.Host = test.host
			if test.origin != "" {
				r.Header.Set("Origin", test.origin)
			}
			if test.site != "" {
				r.Header.Set("Sec-Fetch-Site", test.site)
			}
			if test.supplied != "" {
				r.SetBasicAuth("admin", test.supplied)
			}
			w := httptest.NewRecorder()
			p.handler(newBasicAuth(test.password)).ServeHTTP(w, r)
			if w.Code != test.status || !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
			}
			if test.status == http.StatusUnauthorized && !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
				t.Fatalf("expected Basic challenge, got %q", w.Header().Get("WWW-Authenticate"))
			}
		})
	}
}

func TestProcessStatsAndMap(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "persist?.db")
	stats, err := openStats(database)
	if err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(dir, "game")
	file(t, command, []byte(`#!/bin/sh
	for fd in 0 1 2; do
	  [ -t "$fd" ] || { printf 'fixture fd %s is not a terminal\n' "$fd" >&2; exit 2; }
	done
	printf 'online\n[L4D2STATS/2] flush 1 76561197960265729 416461 0,1,1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0\n'
	while IFS= read -r line; do
	  printf 'fixture received: %s\n' "$line"
	  if [ "$line" = 'quit' ]; then
	    printf '[L4D2STATS/2] flush 1 76561197960265729 - 0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,1'
	    exit 0
	  fi
	done
`), 0700)
	launch := launchConfig{serverDir: dir, gameDir: filepath.Join(dir, "left4dead2"), modsDir: filepath.Join(dir, "mods"), configDir: filepath.Join(dir, "config"), binary: command}
	game := &supervisor{launch: launch, stats: stats, state: "stopped"}
	completeGameSetup(t, stats.db)
	if err := game.start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = game.stop(false) })
	if err := game.changeMap("c1m1_hotel"); err != nil {
		t.Fatal(err)
	}
	if err := game.stop(false); err != nil {
		t.Fatal(err)
	}
	if err := stats.close(); err != nil {
		t.Fatal(err)
	}
	logs := game.logs.snapshot()
	if !slices.Contains(logs, "fixture received: changelevel c1m1_hotel") || !slices.Contains(logs, "fixture received: quit") || slices.Contains(logs, "changelevel c1m1_hotel") || slices.Contains(logs, "quit") || strings.Contains(strings.Join(logs, "\n"), statsPrefixV2) {
		t.Fatalf("unexpected console lines: %q", logs)
	}
	if status, _ := game.status(); status.State != "stopped" || status.PID != 0 {
		t.Fatalf("unexpected status: %+v", status)
	}
	stats, err = openStats(database)
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	players, err := stats.rankings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expected := []rankedPlayer{{Rank: 1, Name: "Ada", SteamID: "76561197960265729", Points: 31, Headshots: 1, Special: 1, Smoker: 1, Campaigns: 1}}
	if !reflect.DeepEqual(players, expected) {
		t.Fatalf("got %+v, want %+v", players, expected)
	}
}

func TestStatsValidationAndConsoleBounds(t *testing.T) {
	stats := &statsStore{queue: make(chan statEvent, 1)}
	out := &console{logs: &logRing{}, stats: stats}
	_, _ = io.WriteString(out, statsPrefixV2+" flush 1 76561197960265729 c3")
	_, _ = io.WriteString(out, "a9 1,1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0\r\n"+statsPrefixV2+" seen 1 76561197960265729 -\n") // The queue is full.
	_, _ = io.WriteString(out, statsPrefixV2+" seen 1 76561197960265729 - 1\n")                                              // Trailing flag is invalid.
	_, _ = io.WriteString(out, statsPrefixV2+" "+strings.Repeat("x", lineLimit*2)+"\n")
	_, _ = io.WriteString(out, strings.Repeat("x", lineLimit*2)+"\nfollowing line\n")
	if got := stats.dropped.Load(); got != 3 {
		t.Fatalf("dropped: %d", got)
	}
	event := <-stats.queue
	if event.name != "\u00e9" || event.points != 2 || event.common != 1 || event.headshot != 1 {
		t.Fatalf("bad event: %+v", event)
	}
	if logs := out.logs.snapshot(); len(logs) != 2 || len(logs[0]) != lineLimit+len(" [truncated]") || logs[1] != "following line" {
		t.Fatalf("console bounds failed")
	}
}

func vpkFixture(name string, version uint32) []byte {
	tree := append([]byte("bsp\x00maps\x00"+name+"\x00"), make([]byte, 18)...)
	tree[len(tree)-2], tree[len(tree)-1] = 0xff, 0xff
	tree = append(tree, 0, 0, 0)
	header := make([]byte, 12)
	if version == 2 {
		header = make([]byte, 28)
	}
	binary.LittleEndian.PutUint32(header, 0x55aa1234)
	binary.LittleEndian.PutUint32(header[4:], version)
	binary.LittleEndian.PutUint32(header[8:], uint32(len(tree)))
	return append(header, tree...)
}

func TestVPKDirectoryAndModToggle(t *testing.T) {
	for _, version := range []uint32{1, 2} {
		data := vpkFixture("custom_map", version)
		maps, err := mapfile.VPKMaps(bytes.NewReader(data))
		if err != nil || !slices.Equal(maps, []string{"custom_map"}) {
			t.Fatalf("version %d: %v %v", version, maps, err)
		}
		for i := range len(data) {
			if _, err := mapfile.VPKMaps(bytes.NewReader(data[:i])); err == nil {
				t.Fatalf("accepted truncated version %d at %d", version, i)
			}
		}
		dir := t.TempDir()
		game, mods := filepath.Join(dir, "game/left4dead2"), filepath.Join(dir, "mods")
		file(t, filepath.Join(game, "maps/c1m1_hotel.bsp"), nil, 0600)
		file(t, filepath.Join(filepath.Dir(game), "left4dead2_dlc2/maps/c6m1_riverbank.bsp"), nil, 0600)
		file(t, filepath.Join(mods, "addons/campaign.vpk"), data, 0600)
		launch := launchConfig{gameDir: game, modsDir: mods, configDir: filepath.Join(dir, "config")}
		if err := launch.prepare(&logRing{}); err != nil {
			t.Fatal(err)
		}
		items, err := listMaps(game)
		if err != nil || len(items) != 3 || items[2].Source != "campaign.vpk" {
			t.Fatalf("catalog: %v %v", items, err)
		}
		if changed, err := toggleMod(mods, "vpk", "campaign.vpk", false); !changed || err != nil {
			t.Fatalf("disable: %v %v", changed, err)
		}
		items, err = listMaps(game)
		if err != nil || len(items) != 2 {
			t.Fatalf("disabled catalog: %v %v", items, err)
		}
		file(t, filepath.Join(mods, "addons/campaign.vpk"), data, 0600)
		if _, err := toggleMod(mods, "vpk", "campaign.vpk", true); !errors.Is(err, errModConflict) {
			t.Fatalf("duplicate: %v", err)
		}
		if err := os.Symlink("campaign.vpk", filepath.Join(mods, "addons/symlink.vpk")); err != nil {
			t.Fatal(err)
		}
		if _, err := toggleMod(mods, "vpk", "symlink.vpk", false); !errors.Is(err, errUnknownMod) {
			t.Fatalf("symlink: %v", err)
		}
	}
}

func TestRCONQuery(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	const testPassword = "test-rcon-password"
	serverErr := make(chan error, 1)

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()

		id, pType, body, err := rcon.ReadPacket(conn)
		if err != nil {
			serverErr <- err
			return
		}
		if pType != rcon.Auth || body != testPassword {
			serverErr <- errors.New("unexpected auth packet")
			return
		}

		// SRCDS quirk: send empty type 0 packet before type 2 auth response
		if err := rcon.WritePacket(conn, id, rcon.ResponseValue, ""); err != nil {
			serverErr <- err
			return
		}
		if err := rcon.WritePacket(conn, id, rcon.AuthResponse, ""); err != nil {
			serverErr <- err
			return
		}

		cmdID, cmdType, cmdBody, err := rcon.ReadPacket(conn)
		if err != nil {
			serverErr <- err
			return
		}
		if cmdType != rcon.ExecCommand || cmdBody != "status" {
			serverErr <- errors.New("unexpected exec packet")
			return
		}

		statusReply := "hostname: Mock L4D2 Server\n" +
			"version : 2.2.4.3 8417 secure (unknown)\n" +
			"udp/ip  : 127.0.0.1:27015 [ public same ]\n" +
			"map     : c2m1_highway\n" +
			"players : 3 humans, 1 bot (8 max)\n"
		if err := rcon.WritePacket(conn, cmdID, rcon.ResponseValue, statusReply); err != nil {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	info := queryRCON(context.Background(), listener.Addr().String(), testPassword)
	if err := <-serverErr; err != nil {
		t.Fatalf("mock server error: %v", err)
	}
	if !info.Reachable || info.Players != 4 || info.MaxPlayers != 8 || info.Map != "c2m1_highway" || info.ServerName != "Mock L4D2 Server" {
		t.Fatalf("invalid info: %+v", info)
	}

	// Test failed auth (id == -1)
	failListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer failListener.Close()
	go func() {
		conn, err := failListener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _, _ = rcon.ReadPacket(conn)
		_ = rcon.WritePacket(conn, -1, rcon.AuthResponse, "")
	}()
	if failInfo := queryRCON(context.Background(), failListener.Addr().String(), "wrong-password"); failInfo.Reachable {
		t.Fatal("expected query to be unreachable on failed auth")
	}

	// Empty password should not query
	if emptyInfo := queryRCON(context.Background(), listener.Addr().String(), ""); emptyInfo.Reachable {
		t.Fatal("expected query to be unreachable with empty password")
	}

	// Malformed status should not be reachable
	if parseStatus("bad data").Reachable {
		t.Fatal("accepted malformed status response")
	}
	if parseStatus("hostname: S\nplayers: 1 humans, 0 bots (8 max)").Reachable {
		t.Fatal("accepted status without map")
	}
	if parseStatus("map: c1m1_hotel\nplayers: 1 humans, 0 bots (8 max)").Reachable {
		t.Fatal("accepted status without hostname")
	}

	// Singular humans/bots and zero players
	singular := parseStatus("hostname: Single\r\nmap: c2m1_highway\r\nplayers: 1 human, 1 bot (4 max)\r\n")
	if !singular.Reachable || singular.Players != 2 || singular.MaxPlayers != 4 || singular.ServerName != "Single" || singular.Map != "c2m1_highway" {
		t.Fatalf("unexpected singular parse: %+v", singular)
	}
	zero := parseStatus("hostname: Zero\nmap: c5m1_waterfront\nplayers: 0 humans, 0 bots (16 max)\n")
	if !zero.Reachable || zero.Players != 0 || zero.MaxPlayers != 16 {
		t.Fatalf("unexpected zero parse: %+v", zero)
	}
}

func TestSupervisorRCONPasswordGeneration(t *testing.T) {
	t.Setenv("RCON_PASSWORD", "")
	s := newSupervisor(launchConfig{}, nil)
	if len(s.rconPassword) != 32 {
		t.Fatalf("expected 32-character rcon password, got %d chars: %q", len(s.rconPassword), s.rconPassword)
	}
	for _, ch := range s.rconPassword {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			t.Fatalf("expected hex characters [0-9a-f], got %c in %s", ch, s.rconPassword)
		}
	}
	initial := s.rconPassword
	s.initRCONPassword()
	if s.rconPassword != initial {
		t.Fatal("initRCONPassword re-generated already initialized password")
	}

	t.Setenv("RCON_PASSWORD", "custom-env-password")
	sEnv := newSupervisor(launchConfig{}, nil)
	if sEnv.rconPassword != "custom-env-password" {
		t.Fatalf("expected custom-env-password, got %q", sEnv.rconPassword)
	}
}

func TestConsoleAction(t *testing.T) {
	// 1. Validation and 409 when stopped
	p := &panel{game: &supervisor{state: "stopped"}, ctx: t.Context()}
	handler := p.handler(newBasicAuth("secret"))

	request := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/console", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Host = "localhost"
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"empty command", `{"command":""}`, 400},
		{"too long command", fmt.Sprintf(`{"command":"%s"}`, strings.Repeat("x", 513)), 400},
		{"newline in command", `{"command":"status\n"}`, 400},
		{"carriage return in command", `{"command":"status\r"}`, 400},
		{"null byte in command", `{"command":"status\u0000"}`, 400},
		{"stopped returns 409", `{"command":"status"}`, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := request(tc.body)
			if w.Code != tc.status {
				t.Fatalf("got status %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
			if tc.status == 409 {
				var errResp struct {
					Error string `json:"error"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil || errResp.Error != "game process is not running" {
					t.Fatalf("unexpected error response: %s", w.Body.String())
				}
			}
		})
	}

	// 2. Command delivery when running
	dir := t.TempDir()
	command := filepath.Join(dir, "game")
	file(t, command, []byte(`#!/bin/sh
for fd in 0 1 2; do
  [ -t "$fd" ] || exit 2
done
printf 'online\n'
while IFS= read -r line; do
  printf 'fixture: %s\n' "$line"
  if [ "$line" = 'quit' ]; then
    exit 0
  fi
done
`), 0700)
	launch := launchConfig{serverDir: dir, gameDir: filepath.Join(dir, "left4dead2"), modsDir: filepath.Join(dir, "mods"), configDir: filepath.Join(dir, "config"), binary: command}
	stats, err := openStats(filepath.Join(dir, "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stats.close() })
	completeGameSetup(t, stats.db)
	game := newSupervisor(launch, stats)
	game.rconPassword = "fixture-rcon-pass"
	if err := game.start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = game.stop(false) })

	panelRunning := &panel{game: game, ctx: t.Context()}
	handlerRunning := panelRunning.handler(newBasicAuth("secret"))

	reqRunning := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/console", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Host = "localhost"
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handlerRunning.ServeHTTP(w, r)
		return w
	}

	w := reqRunning(`{"command":"echo hello"}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 No Content, got %d: %s", w.Code, w.Body.String())
	}
	if !slices.Contains(game.logs.snapshot(), "> echo hello") {
		t.Fatalf("expected log to contain '> echo hello', got: %q", game.logs.snapshot())
	}

	// Redaction test: command with secret
	w = reqRunning(`{"command":"rcon_password fixture-rcon-pass"}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 No Content, got %d: %s", w.Code, w.Body.String())
	}
	logs := game.logs.snapshot()
	if !slices.Contains(logs, "> rcon_password [redacted]") {
		t.Fatalf("expected redacted log, got: %q", logs)
	}
	for _, l := range logs {
		if strings.Contains(l, "fixture-rcon-pass") {
			t.Fatalf("secret leaked into log: %s", l)
		}
	}
}

func TestEventsStream(t *testing.T) {
	eventsKeepalive = 50 * time.Millisecond
	defer func() { eventsKeepalive = 15 * time.Second }()

	game := newSupervisor(launchConfig{}, nil)
	game.logs.add("[panel] Initial backlog line")

	p := &panel{game: game, ctx: t.Context()}
	server := httptest.NewServer(p.handler(newBasicAuth("secret")))
	defer server.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("admin", "secret")
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", res.StatusCode)
	}
	if res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("expected Content-Type text/event-stream, got %q", res.Header.Get("Content-Type"))
	}
	if res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("expected X-Accel-Buffering no, got %q", res.Header.Get("X-Accel-Buffering"))
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control no-store, got %q", res.Header.Get("Cache-Control"))
	}

	scanner := bufio.NewScanner(res.Body)

	readEvent := func() (string, string) {
		t.Helper()
		var evName, evData string
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if evName != "" || evData != "" {
					return evName, evData
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				return "comment", strings.TrimPrefix(line, ": ")
			}
			if strings.HasPrefix(line, "event: ") {
				evName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				evData = strings.TrimPrefix(line, "data: ")
			}
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("scanner error: %v", err)
		}
		return evName, evData
	}

	// 1. Initial status event
	name, data := readEvent()
	if name != "status" {
		t.Fatalf("expected event 'status', got %q (%q)", name, data)
	}
	var status gameStatus
	if err := json.Unmarshal([]byte(data), &status); err != nil || status.State != "stopped" {
		t.Fatalf("unexpected status event data: %s", data)
	}

	// 2. Initial logs event
	name, data = readEvent()
	if name != "logs" {
		t.Fatalf("expected event 'logs', got %q (%q)", name, data)
	}
	var logsPayload struct {
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal([]byte(data), &logsPayload); err != nil || !slices.Contains(logsPayload.Lines, "[panel] Initial backlog line") {
		t.Fatalf("unexpected logs event data: %s", data)
	}

	// 3. Real-time log broadcast
	game.logs.add("[panel] Live broadcast test")
	name, data = readEvent()
	if name != "log" {
		t.Fatalf("expected event 'log', got %q (%q)", name, data)
	}
	var logPayload struct {
		Line string `json:"line"`
	}
	if err := json.Unmarshal([]byte(data), &logPayload); err != nil || logPayload.Line != "[panel] Live broadcast test" {
		t.Fatalf("unexpected log event data: %s", data)
	}
	// 4. Mods event broadcast
	game.broadcastMods()
	name, data = readEvent()
	if name != "mods" || data != "{}" {
		t.Fatalf("expected event 'mods' with '{}', got %q (%q)", name, data)
	}

	// 5. Status event broadcast
	game.broadcastStatus()
	name, data = readEvent()
	if name != "status" {
		t.Fatalf("expected event 'status', got %q (%q)", name, data)
	}

	// 6. Keepalive
	for {
		name, data = readEvent()
		if name == "comment" && strings.Contains(data, "keepalive") {
			break
		}
	}

	// 5. Clean disconnect
	if game.subscriberCount() != 1 {
		t.Fatalf("expected 1 subscriber, got %d", game.subscriberCount())
	}
	res.Body.Close()

	deadline := time.Now().Add(2 * time.Second)
	for game.subscriberCount() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if game.subscriberCount() != 0 {
		t.Fatalf("expected 0 subscribers after disconnect, got %d", game.subscriberCount())
	}
}

func file(t *testing.T, path string, contents []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, mode); err != nil {
		t.Fatal(err)
	}
}

func TestParameterInferenceEngine(t *testing.T) {
	// 1. Specific custom commands coverage
	tests := []struct {
		name       string
		desc       string
		paramCheck func(t *testing.T, params []CommandParam)
	}{
		{
			name: "sm_vomitplayer",
			desc: "Vomit on target player",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_sethpplayer",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" || params[1].Min == nil || *params[1].Min != 1.0 {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_speedplayer",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_godmode",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "enum" || !slices.Equal(params[1].Options, []string{"0", "1"}) {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_respawn",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player_multi" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_colorplayer",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "color" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_changehp",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_setexplosion",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_incapplayer",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_sizeplayer",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" || params[1].Min == nil {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_dontrush",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "enum" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_airstrike",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_gnomerain",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_gnomewipe",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 0 {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_l4drain",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_colortarget",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "color" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_sizetarget",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_shakeplayer",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_charge",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_weaponrain",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "text" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_bleedplayer",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_ignite",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_teleport",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "player" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_acidspill",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_adren",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_temphp",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "number" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_revive",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_oldmovie",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_shove",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_respawnex",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player_multi" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_slay",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "player" || !params[0].Required {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_kick",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "player" || params[1].Type != "text" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_ban",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 3 || params[0].Type != "player" || params[1].Type != "number" || params[2].Type != "text" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
		{
			name: "sm_cvar",
			desc: "",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 || params[0].Type != "text" || params[1].Type != "text" {
					t.Fatalf("unexpected params: %+v", params)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			params := inferCommandParams(tc.name, tc.desc)
			tc.paramCheck(t, params)
		})
	}

	// 2. Generic token parser coverage
	genericTests := []struct {
		desc       string
		paramCheck func(t *testing.T, params []CommandParam)
	}{
		{
			desc: "sm_slap <#userid|name> [damage]",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 {
					t.Fatalf("expected 2 params, got %d: %+v", len(params), params)
				}
				if params[0].Type != "player" || !params[0].Required || params[0].Name != "target" {
					t.Errorf("param 0 mismatch: %+v", params[0])
				}
				if params[1].Type != "number" || params[1].Required || params[1].Name != "damage" {
					t.Errorf("param 1 mismatch: %+v", params[1])
				}
			},
		},
		{
			desc: "sm_beacon <target> [0/1]",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 {
					t.Fatalf("expected 2 params, got %d: %+v", len(params), params)
				}
				if params[0].Type != "player" || !params[0].Required {
					t.Errorf("param 0 mismatch: %+v", params[0])
				}
				if params[1].Type != "enum" || params[1].Required || !slices.Equal(params[1].Options, []string{"0", "1"}) {
					t.Errorf("param 1 mismatch: %+v", params[1])
				}
			},
		},
		{
			desc: "sm_cvar <cvar> [value]",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 {
					t.Fatalf("expected 2 params, got %d: %+v", len(params), params)
				}
				if params[0].Type != "text" || !params[0].Required || params[0].Name != "cvar" {
					t.Errorf("param 0 mismatch: %+v", params[0])
				}
				if params[1].Type != "text" || params[1].Required || params[1].Name != "value" {
					t.Errorf("param 1 mismatch: %+v", params[1])
				}
			},
		},
		{
			desc: "<target> <R G B A>",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 2 {
					t.Fatalf("expected 2 params, got %d: %+v", len(params), params)
				}
				if params[0].Type != "player" || !params[0].Required {
					t.Errorf("param 0 mismatch: %+v", params[0])
				}
				if params[1].Type != "color" || !params[1].Required || params[1].Name != "color" {
					t.Errorf("param 1 mismatch: %+v", params[1])
				}
			},
		},
		{
			desc: "sm_respawn <player1> [player2] ... [playerN]",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 {
					t.Fatalf("expected 1 param, got %d: %+v", len(params), params)
				}
				if params[0].Type != "player_multi" || !params[0].Required {
					t.Errorf("param 0 mismatch: %+v", params[0])
				}
			},
		},
		{
			desc: "[amount]",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "number" || params[0].Required {
					t.Fatalf("expected 1 optional number param, got: %+v", params)
				}
			},
		},
		{
			desc: "[value]",
			paramCheck: func(t *testing.T, params []CommandParam) {
				if len(params) != 1 || params[0].Type != "number" || params[0].Required {
					t.Fatalf("expected 1 optional number param, got: %+v", params)
				}
			},
		},
	}

	for _, gt := range genericTests {
		t.Run(gt.desc, func(t *testing.T) {
			params := parseDescriptionTokens(gt.desc)
			gt.paramCheck(t, params)
		})
	}
}

func TestCommandsBridgeStreamingAndTimeout(t *testing.T) {
	// 1. Line streaming for commands
	b := newCommandsBridge()
	nonce := "0123456789abcdef0123456789abcdef"
	doneCmd := make(chan struct{})
	reqCmd := &pendingRequest[CommandInfo]{doneChan: doneCmd, items: []CommandInfo{}}
	b.pendingCmd[nonce] = reqCmd

	b.receive("[L4D2CMD/1] " + nonce + " start")
	b.receive("[L4D2CMD/1] " + nonce + " item sm_slap 2 b 736c6170 66756e2e736d78") // desc: "slap", plugin: "fun.smx"
	b.receive("[L4D2CMD/1] " + nonce + " done 1")

	select {
	case <-doneCmd:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for command done channel")
	}

	if len(reqCmd.items) != 1 {
		t.Fatalf("expected 1 command item, got %d", len(reqCmd.items))
	}
	cmd := reqCmd.items[0]
	if cmd.Name != "sm_slap" || cmd.Description != "slap" || cmd.Plugin != "fun.smx" || cmd.AdminFlags != 2 || cmd.FlagLetters != "b" {
		t.Fatalf("unexpected command item: %+v", cmd)
	}

	// 2. Line streaming for players
	donePly := make(chan struct{})
	reqPly := &pendingRequest[PlayerInfo]{doneChan: donePly, items: []PlayerInfo{}}
	b.pendingPly[nonce] = reqPly

	b.receive("[L4D2PLY/1] " + nonce + " start")
	b.receive("[L4D2PLY/1] " + nonce + " item 2 2 1 100 0 4e69636b")   // Nick
	b.receive("[L4D2PLY/1] " + nonce + " item 3 3 0 0 1 5a6f6d626965") // Zombie
	b.receive("[L4D2PLY/1] " + nonce + " done 2")

	select {
	case <-donePly:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for player done channel")
	}

	if len(reqPly.items) != 2 {
		t.Fatalf("expected 2 players, got %d", len(reqPly.items))
	}
	p1 := reqPly.items[0]
	if p1.UserID != 2 || p1.Name != "Nick" || p1.Team != 2 || p1.TeamName != "Survivor" || !p1.Alive || p1.Health != 100 || p1.Bot {
		t.Fatalf("unexpected player 1: %+v", p1)
	}
	p2 := reqPly.items[1]
	if p2.UserID != 3 || p2.Name != "Zombie" || p2.Team != 3 || p2.TeamName != "Infected" || p2.Alive || p2.Health != 0 || !p2.Bot {
		t.Fatalf("unexpected player 2: %+v", p2)
	}

	// 3. Line interception in console.flush()
	logs := &logRing{}
	child := &gameProcess{commands: b}
	c := &console{logs: logs, child: child, line: make([]byte, 0, lineLimit)}

	lines := []string{
		"[L4D2CMD/1] " + nonce + " start\n",
		"[L4D2PLY/1] " + nonce + " start\n",
		"sm_panel_commands " + nonce + "\n",
		"sm_panel_players " + nonce + "\n",
		"visible game log line\n",
	}
	for _, l := range lines {
		_, _ = c.Write([]byte(l))
	}
	c.flush()

	snapshot := logs.snapshot()
	if len(snapshot) != 1 || snapshot[0] != "visible game log line" {
		t.Fatalf("unexpected intercepted logs: %q", snapshot)
	}

	// 4. Timeout handling on fetchCommands and fetchPlayers
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rPipe.Close()
	defer wPipe.Close()

	dummyProcess := &gameProcess{
		console:   wPipe,
		consoleFD: int(wPipe.Fd()),
		done:      make(chan struct{}),
		commands:  b,
	}
	b.timeout = 30 * time.Millisecond

	_, err = b.fetchCommands(dummyProcess)
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("expected timeout error for fetchCommands, got %v", err)
	}

	_, err = b.fetchPlayers(dummyProcess)
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("expected timeout error for fetchPlayers, got %v", err)
	}
}

func TestCommandsHTTPEndpoints(t *testing.T) {
	// 1. Stopped state endpoints
	pStopped := &panel{game: &supervisor{state: "stopped"}, ctx: t.Context()}
	hStopped := pStopped.handler(newBasicAuth("secret"))

	req := func(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Host = "localhost"
		r.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// GET /api/commands when stopped
	w := req(hStopped, http.MethodGet, "/api/commands", "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var cmdResp struct {
		Available bool          `json:"available"`
		Commands  []CommandInfo `json:"commands"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cmdResp); err != nil {
		t.Fatal(err)
	}
	if cmdResp.Available || len(cmdResp.Commands) != 0 {
		t.Fatalf("expected available false and 0 commands, got %+v", cmdResp)
	}

	// GET /api/players when stopped
	w = req(hStopped, http.MethodGet, "/api/players", "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var plyResp struct {
		Players []PlayerInfo `json:"players"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &plyResp); err != nil {
		t.Fatal(err)
	}
	if len(plyResp.Players) != 0 {
		t.Fatalf("expected 0 players, got %+v", plyResp)
	}

	// POST /api/commands/execute when stopped
	w = req(hStopped, http.MethodPost, "/api/commands/execute", `{"command":"sm_sethpplayer","args":"#2 100"}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when stopped, got %d", w.Code)
	}

	// Validation checks on execute
	w = req(hStopped, http.MethodPost, "/api/commands/execute", `{}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for empty payload, got %d", w.Code)
	}
	w = req(hStopped, http.MethodPost, "/api/commands/execute", fmt.Sprintf(`{"command":"%s"}`, strings.Repeat("x", 513)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for too long command, got %d", w.Code)
	}
	w = req(hStopped, http.MethodPost, "/api/commands/execute", `{"command":"sm_slap\n"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for newline, got %d", w.Code)
	}

	// 2. Running state with mock game process
	dir := t.TempDir()
	command := filepath.Join(dir, "game")
	script := `#!/bin/sh
for fd in 0 1 2; do
  [ -t "$fd" ] || exit 2
done
printf 'online\n'
while IFS= read -r line; do
  case "$line" in
  quit) exit 0 ;;
  sm_panel_commands\ *)
    nonce="${line#sm_panel_commands }"
    printf '[L4D2CMD/1] %s start\n' "$nonce"
    printf '[L4D2CMD/1] %s item sm_sethpplayer 2 b 736574206870 66756e2e736d78\n' "$nonce"
    printf '[L4D2CMD/1] %s done 1\n' "$nonce"
    ;;
  sm_panel_players\ *)
    nonce="${line#sm_panel_players }"
    printf '[L4D2PLY/1] %s start\n' "$nonce"
    printf '[L4D2PLY/1] %s item 2 2 1 100 0 4e69636b\n' "$nonce"
    printf '[L4D2PLY/1] %s done 1\n' "$nonce"
    ;;
  *)
    printf '%s\n' "$line"
    ;;
  esac
done
`
	file(t, command, []byte(script), 0700)
	launch := launchConfig{serverDir: dir, gameDir: filepath.Join(dir, "left4dead2"), modsDir: filepath.Join(dir, "mods"), configDir: filepath.Join(dir, "config"), binary: command}
	stats, err := openStats(filepath.Join(dir, "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stats.close() })
	completeGameSetup(t, stats.db)
	game := newSupervisor(launch, stats)
	if err := game.start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = game.stop(false) })

	panelRunning := &panel{game: game, ctx: t.Context()}
	hRunning := panelRunning.handler(newBasicAuth("secret"))

	// GET /api/commands when running
	w = req(hRunning, http.MethodGet, "/api/commands", "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cmdResp); err != nil {
		t.Fatal(err)
	}
	if !cmdResp.Available || len(cmdResp.Commands) != 1 {
		t.Fatalf("expected available true and 1 command, got %+v", cmdResp)
	}
	if cmdResp.Commands[0].Name != "sm_sethpplayer" || len(cmdResp.Commands[0].Params) != 2 {
		t.Fatalf("unexpected inferred command: %+v", cmdResp.Commands[0])
	}

	// Verify caching on supervisor
	game.cmdMu.Lock()
	cached := game.commandsCached
	game.cmdMu.Unlock()
	if !cached {
		t.Fatal("expected commands to be cached on supervisor")
	}

	// POST /api/commands/refresh
	w = req(hRunning, http.MethodPost, "/api/commands/refresh", `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cmdResp); err != nil {
		t.Fatal(err)
	}
	if !cmdResp.Available || len(cmdResp.Commands) != 1 {
		t.Fatalf("expected available true and 1 command after refresh, got %+v", cmdResp)
	}

	// GET /api/players when running
	w = req(hRunning, http.MethodGet, "/api/players", "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &plyResp); err != nil {
		t.Fatal(err)
	}
	if len(plyResp.Players) != 1 || plyResp.Players[0].Name != "Nick" || plyResp.Players[0].UserID != 2 {
		t.Fatalf("unexpected players: %+v", plyResp)
	}

	// POST /api/commands/execute with command + args
	w = req(hRunning, http.MethodPost, "/api/commands/execute", `{"command":"sm_sethpplayer","args":"#2 100"}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 No Content, got %d: %s", w.Code, w.Body.String())
	}
	if !slices.Contains(game.logs.snapshot(), "sm_sethpplayer #2 100") {
		t.Fatalf("expected log to contain echoed command, got: %q", game.logs.snapshot())
	}

	// POST /api/commands/execute with full_command
	w = req(hRunning, http.MethodPost, "/api/commands/execute", `{"full_command":"sm_slap #2 10"}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 No Content, got %d: %s", w.Code, w.Body.String())
	}
	if !slices.Contains(game.logs.snapshot(), "sm_slap #2 10") {
		t.Fatalf("expected log to contain echoed full_command, got: %q", game.logs.snapshot())
	}

	// Test cache invalidation on map change
	if err := game.changeMap("c1m2_streets"); err != nil {
		t.Fatal(err)
	}
	game.cmdMu.Lock()
	cached = game.commandsCached
	game.cmdMu.Unlock()
	if cached {
		t.Fatal("expected commands cache to be invalidated on map change")
	}
}
