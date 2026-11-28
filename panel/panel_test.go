package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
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

func TestA2SChallenge(t *testing.T) {
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	answer := make(chan error, 1)
	go func() {
		var data [128]byte
		n, peer, err := listener.ReadFromUDP(data[:])
		if err != nil {
			answer <- err
			return
		}
		request := string(data[:n])
		challenge := "abcd"
		if _, err = listener.WriteToUDP([]byte("\xff\xff\xff\xffA"+challenge), peer); err != nil {
			answer <- err
			return
		}
		n, peer, err = listener.ReadFromUDP(data[:])
		if err != nil {
			answer <- err
			return
		}
		if request != "\xff\xff\xff\xffTSource Engine Query\x00" || string(data[:n]) != request+challenge {
			answer <- errors.New("invalid A2S request or challenge exchange")
			return
		}
		_, err = listener.WriteToUDP([]byte("\xff\xff\xff\xffI\x11Test server\x00c1m1_hotel\x00left4dead2\x00L4D2\x00\x00\x00\x03\x08\x00dl\x00\x01version\x00"), peer)
		answer <- err
	}()
	info := queryServer(context.Background(), listener.LocalAddr().String())
	if err := <-answer; err != nil {
		t.Fatal(err)
	}
	if !info.Reachable || info.Players != 3 || info.MaxPlayers != 8 || info.Map != "c1m1_hotel" || info.ServerName != "Test server" {
		t.Fatalf("invalid info: %+v", info)
	}
	if parseInfo([]byte("I\x11bad data")).Reachable {
		t.Fatal("accepted a malformed A2S response")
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
