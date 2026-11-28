package main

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
)

func TestRequestGuards(t *testing.T) {
	p := &panel{game: &supervisor{state: "stopped"}, ctx: t.Context()}
	for _, test := range []struct {
		name, host, password, supplied, origin, site, media string
		status                                              int
	}{
		{name: "localhost with port", host: "localhost:8080", status: 200},
		{name: "literal IPv4", host: "127.0.0.1:8080", status: 200},
		{name: "literal IPv6", host: "[::1]:8080", status: 200},
		{name: "rebinding host", host: "external.example", status: 403},
		{name: "mismatched auth", host: "external.example", password: "secret", supplied: "wrong", status: 401},
		{name: "auth with custom host", host: "external.example", password: "secret", supplied: "secret", status: 200},
		{name: "wrong origin scheme", host: "localhost:8080", origin: "https://localhost:8080", media: "application/json", status: 403},
		{name: "wrong origin port", host: "localhost:8080", origin: "http://localhost:8081", media: "application/json", status: 403},
		{name: "cross-site", host: "localhost:8080", site: "cross-site", media: "application/json", status: 403},
		{name: "cross-origin same-site", host: "localhost:8080", site: "same-site", media: "application/json", status: 403},
		{name: "form mutation", host: "localhost:8080", media: "text/plain", status: 415},
		{name: "same origin allowed", host: "localhost:8080", origin: "http://localhost:8080", site: "same-origin", media: "application/json", status: 400},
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
			p.handler(test.password).ServeHTTP(w, r)
			if w.Code != test.status || !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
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
	printf 'online\n[L4D2STATS/1] special 76561197960265729 416461 1\n'
	while IFS= read -r line; do
	  printf 'fixture received: %s\n' "$line"
	  if [ "$line" = 'quit' ]; then
	    printf '[L4D2STATS/1] finale 76561197960265729 - 0'
	    exit 0
	  fi
	done
`), 0700)
	launch := launchConfig{serverDir: dir, gameDir: filepath.Join(dir, "left4dead2"), modsDir: filepath.Join(dir, "mods"), configDir: filepath.Join(dir, "config"), binary: command}
	game := &supervisor{launch: launch, stats: stats, state: "stopped"}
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
	if !slices.Contains(logs, "fixture received: changelevel c1m1_hotel") || !slices.Contains(logs, "fixture received: quit") || slices.Contains(logs, "changelevel c1m1_hotel") || slices.Contains(logs, "quit") || strings.Contains(strings.Join(logs, "\n"), statsPrefix) {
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
	expected := []rankedPlayer{{Rank: 1, Name: "Ada", SteamID: "76561197960265729", Points: 31, Headshots: 1, Special: 1, Campaigns: 1}}
	if !reflect.DeepEqual(players, expected) {
		t.Fatalf("got %+v, want %+v", players, expected)
	}
}

func TestStatsValidationAndConsoleBounds(t *testing.T) {
	stats := &statsStore{queue: make(chan statEvent, 1)}
	out := &console{logs: &logRing{}, stats: stats}
	_, _ = io.WriteString(out, statsPrefix+" common 76561197960265729 c3")
	_, _ = io.WriteString(out, "a9 1\r\n"+statsPrefix+" seen 76561197960265729 - 0\n") // The queue is full.
	_, _ = io.WriteString(out, statsPrefix+" seen 76561197960265729 - 1\n")            // Only kills can set the flag.
	_, _ = io.WriteString(out, statsPrefix+" "+strings.Repeat("x", lineLimit*2)+"\n")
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
		maps, err := vpkMaps(bytes.NewReader(data))
		if err != nil || !slices.Equal(maps, []string{"custom_map"}) {
			t.Fatalf("version %d: %v %v", version, maps, err)
		}
		for i := range len(data) {
			if _, err := vpkMaps(bytes.NewReader(data[:i])); err == nil {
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

		id, pType, body, err := readRCONPacket(conn)
		if err != nil {
			serverErr <- err
			return
		}
		if pType != rconAuth || body != testPassword {
			serverErr <- errors.New("unexpected auth packet")
			return
		}

		// SRCDS quirk: send empty type 0 packet before type 2 auth response
		if err := writeRCONPacket(conn, id, rconResponseVal, ""); err != nil {
			serverErr <- err
			return
		}
		if err := writeRCONPacket(conn, id, rconAuthResponse, ""); err != nil {
			serverErr <- err
			return
		}

		cmdID, cmdType, cmdBody, err := readRCONPacket(conn)
		if err != nil {
			serverErr <- err
			return
		}
		if cmdType != rconExecCommand || cmdBody != "status" {
			serverErr <- errors.New("unexpected exec packet")
			return
		}

		statusReply := "hostname: Mock L4D2 Server\n" +
			"version : 2.2.4.3 8417 secure (unknown)\n" +
			"udp/ip  : 127.0.0.1:27015 [ public same ]\n" +
			"map     : c2m1_highway\n" +
			"players : 3 humans, 1 bot (8 max)\n"
		if err := writeRCONPacket(conn, cmdID, rconResponseVal, statusReply); err != nil {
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
		_, _, _, _ = readRCONPacket(conn)
		_ = writeRCONPacket(conn, -1, rconAuthResponse, "")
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
	handler := p.handler("")

	request := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/console", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Host = "localhost"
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
	game := newSupervisor(launch, nil)
	game.rconPassword = "fixture-rcon-pass"
	if err := game.start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = game.stop(false) })

	panelRunning := &panel{game: game, ctx: t.Context()}
	handlerRunning := panelRunning.handler("")

	reqRunning := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/console", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Host = "localhost"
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
	server := httptest.NewServer(p.handler(""))
	defer server.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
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
	if res.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("expected Cache-Control no-cache, got %q", res.Header.Get("Cache-Control"))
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
