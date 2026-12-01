package panel

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseStatusFullAndRCONStats(t *testing.T) {
	rawStatus := strings.Join([]string{
		`hostname: Co-op Test Server`,
		`version : 2.2.2.8   9001   secure`,
		`udp/ip  : 0.0.0.0:27015`,
		`map     : c1m1_hotel at: 0 x, 0 y, 0 z`,
		`players : 2 humans, 1 bots (8 max)`,
		`# userid name uniqueid connected ping loss state adr`,
		`# 12 1 "Alice" STEAM_1:0:12345 12:34 45 2 active 192.168.1.50:27005`,
		`# 15 2 "Bob "The" Builder" STEAM_1:1:67890 01:02:03 80 0 spawning 10.0.0.9:27005`,
		`# 18 3 "Coach" BOT active`,
		`#end`,
	}, "\n")

	info, players := parseStatusFull(rawStatus)
	if !info.Reachable {
		t.Fatal("expected Reachable=true")
	}
	if info.ServerName != "Co-op Test Server" {
		t.Fatalf("ServerName = %q", info.ServerName)
	}
	if info.Map != "c1m1_hotel" {
		t.Fatalf("Map = %q", info.Map)
	}
	if info.Humans != 2 || info.Bots != 1 || info.Players != 3 || info.MaxPlayers != 8 {
		t.Fatalf("unexpected counts: %+v", info)
	}
	if info.Version != "2.2.2.8 9001 secure" {
		t.Fatalf("Version = %q", info.Version)
	}
	if len(players) != 3 {
		t.Fatalf("len(players) = %d, want 3", len(players))
	}

	if players[0].UserID != 12 || players[0].Name != "Alice" || players[0].Steam2 != "STEAM_1:0:12345" ||
		players[0].Connected != "12:34" || players[0].Ping != 45 || players[0].Loss != 2 || players[0].State != "active" || players[0].Bot {
		t.Fatalf("unexpected player 0: %+v", players[0])
	}
	if players[1].UserID != 15 || players[1].Name != `Bob "The" Builder` || players[1].Steam2 != "STEAM_1:1:67890" ||
		players[1].Connected != "01:02:03" || players[1].Ping != 80 || players[1].Loss != 0 || players[1].State != "spawning" {
		t.Fatalf("unexpected player 1: %+v", players[1])
	}
	if players[2].UserID != 18 || players[2].Name != "Coach" || !players[2].Bot || players[2].State != "active" {
		t.Fatalf("unexpected player 2: %+v", players[2])
	}

	rawJSON, err := json.Marshal(players)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "192.168.1.50") || strings.Contains(string(rawJSON), "10.0.0.9") {
		t.Fatalf("player JSON leaked IP address: %s", rawJSON)
	}

	validStats := "CPU    In (KB/s)  Out (KB/s)  Uptime  Map changes  FPS      Players  Connects\n12.50  3.20       8.40        145     4            30.00    2        19\n"
	if !parseRCONStats(validStats, &info) {
		t.Fatal("expected parseRCONStats to succeed")
	}
	if !info.StatsAvailable || info.CPUPercent != 12.5 || info.NetInKBps != 3.2 || info.NetOutKBps != 8.4 ||
		info.EngineUptimeMinutes != 145 || info.MapChanges != 4 || info.FPS != 30.0 || info.Connects != 19 {
		t.Fatalf("unexpected stats: %+v", info)
	}

	var badInfo queryInfo
	if parseRCONStats("CPU In Out Uptime Map changes FPS Players Connects\nnot a number\n", &badInfo) {
		t.Fatal("expected malformed stats to fail")
	}
	if badInfo.StatsAvailable {
		t.Fatal("expected StatsAvailable=false on malformed stats")
	}
}

func TestQueryRCONFullStatusAndStats(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			id, ptype, body, err := readRCONPacket(conn)
			if err != nil {
				return
			}
			switch ptype {
			case rconAuth:
				if body == "secret" {
					_ = writeRCONPacket(conn, id, rconAuthResponse, "")
				} else {
					_ = writeRCONPacket(conn, -1, rconAuthResponse, "")
				}
			case rconExecCommand:
				switch body {
				case "status":
					_ = writeRCONPacket(conn, id, rconResponseVal, "hostname: Mock L4D2\nversion : 2.2.2.8 secure\nmap     : c2m1_highway\nplayers : 1 humans, 0 bots (4 max)\n# 7 1 \"Zoey\" STEAM_1:0:100 05:00 25 0 active 127.0.0.1:27005\n")
				case "stats":
					_ = writeRCONPacket(conn, id, rconResponseVal, "CPU    In (KB/s)  Out (KB/s)  Uptime  Map changes  FPS      Players  Connects\n5.00   1.10       2.20        60      2            29.97    1        5\n")
				}
			}
		}
	}()

	info, players := queryRCONFull(context.Background(), ln.Addr().String(), "secret")
	if !info.Reachable || !info.StatsAvailable {
		t.Fatalf("expected Reachable and StatsAvailable, got %+v", info)
	}
	if info.Map != "c2m1_highway" || info.FPS != 29.97 || info.Connects != 5 {
		t.Fatalf("unexpected info: %+v", info)
	}
	if len(players) != 1 || players[0].Name != "Zoey" || players[0].Ping != 25 {
		t.Fatalf("unexpected players: %+v", players)
	}
}

func TestStatsStoreServerTotals(t *testing.T) {
	var nilStore *statsStore
	totals, err := nilStore.serverTotals(context.Background())
	if err != nil || totals.Available {
		t.Fatalf("nil store: totals=%+v err=%v", totals, err)
	}

	store, err := openStats(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()

	emptyTotals, err := store.serverTotals(context.Background())
	if err != nil || !emptyTotals.Available || emptyTotals.TrackedPlayers != 0 {
		t.Fatalf("empty store: totals=%+v err=%v", emptyTotals, err)
	}

	now := time.Now().Unix()
	_, err = store.db.Exec(`INSERT INTO players (steam_id, name, points, common_kills, special_kills, headshots, revives, campaigns, last_seen) VALUES
		(76561198000000001, 'A', 100, 10, 2, 3, 1, 1, ?),
		(76561198000000002, 'B', 200, 20, 4, 5, 2, 0, ?),
		(76561198000000003, 'C', 300, 30, 6, 7, 3, 2, ?)`,
		now-3600,     // within 24h
		now-3*86400,  // within 7d
		now-30*86400, // older than 7d
	)
	if err != nil {
		t.Fatal(err)
	}
	store.dropped.Store(4)

	got, err := store.serverTotals(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Available || got.TrackedPlayers != 3 || got.Active24h != 1 || got.Active7d != 2 ||
		got.TotalPoints != 600 || got.TotalCommonKills != 60 || got.TotalSpecialKills != 12 ||
		got.TotalHeadshots != 15 || got.TotalRevives != 6 || got.TotalCampaigns != 3 || got.DroppedEvents != 4 {
		t.Fatalf("unexpected totals: %+v", got)
	}
}

func TestServerStatsEndpoint(t *testing.T) {
	// 1. Stopped with nil stats/dirs
	pStopped := &panel{
		game: &supervisor{state: "stopped"},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/server/stats", nil)
	rec := httptest.NewRecorder()
	pStopped.serverStats(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stopped status = %d", rec.Code)
	}
	var respStopped serverStatsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &respStopped); err != nil {
		t.Fatal(err)
	}
	if respStopped.Status.State != "stopped" || respStopped.Players == nil || len(respStopped.Players) != 0 ||
		respStopped.PlayersAvailable || respStopped.PlayersSource != "none" ||
		respStopped.Totals.Available || respStopped.Mods.Available {
		t.Fatalf("unexpected stopped response: %+v", respStopped)
	}

	// 2. Running with bridge players enriched by RCON + Spectator + SQLite totals + config + mods
	dir := t.TempDir()
	gameDir := filepath.Join(dir, "left4dead2")
	modsDir := filepath.Join(dir, "mods")
	if err := os.MkdirAll(filepath.Join(gameDir, "addons"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(gameDir, "addons", "sourcemod", "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(modsDir, "addons"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(modsDir, "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(gameDir, "addons", "a.vpk"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(modsDir, "addons", "b.vpk"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(gameDir, "addons", "sourcemod", "plugins", "p.smx"), []byte("1"), 0o644)

	store, err := openStats(filepath.Join(dir, "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	_, _ = store.db.Exec(`INSERT INTO players (steam_id, name, points, common_kills, special_kills, headshots, revives, campaigns, last_seen) VALUES (76561198000000001, 'Alice', 50, 0, 0, 0, 0, 0, ?)`, time.Now().Unix())
	t.Setenv("GAMEMODE", "coop")
	_ = saveConfig(store.db, map[string]string{"z_difficulty": "Hard", "sv_gametypes": "coop"})

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	bridge := newCommandsBridge()
	child := &gameProcess{
		cmd:       &exec.Cmd{Process: &os.Process{Pid: 12345}},
		console:   pw,
		done:      make(chan struct{}),
		consoleFD: int(pw.Fd()),
		started:   time.Now(),
		bridge: &configBridge{
			ready: true,
			live:  map[string]string{"z_difficulty": "Impossible"},
		},
		commands: bridge,
	}
	sup := &supervisor{
		state: "running",
		child: child,
		query: queryInfo{Reachable: true, Map: "c1m1_hotel", Players: 2, Humans: 2, MaxPlayers: 4},
		rconPlayers: []PlayerInfo{
			{UserID: 12, Name: "Alice", Steam2: "STEAM_1:0:1", Ping: 33, Loss: 1, Connected: "10:00", State: "active"},
			{UserID: 14, Name: "Spec", Steam2: "STEAM_1:0:2", Ping: 44, Loss: 0, Connected: "02:00", State: "active"},
		},
	}

	// Answer the bridge player list request asynchronously.
	go func() {
		buf := make([]byte, 512)
		n, err := pr.Read(buf)
		if err != nil {
			return
		}
		line := strings.TrimSpace(string(buf[:n]))
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "sm_panel_players" {
			nonce := fields[1]
			bridge.receive(plyPrefix + " " + nonce + " item 14 1 0 0 0 " + hex.EncodeToString([]byte("Spec")) + " STEAM_1:0:2")
			bridge.receive(plyPrefix + " " + nonce + " item 12 2 1 100 0 " + hex.EncodeToString([]byte("Alice")) + " STEAM_1:0:1")
			bridge.receive(plyPrefix + " " + nonce + " done")
		}
	}()

	pRunning := &panel{
		game:    sup,
		stats:   store,
		gameDir: gameDir,
		modsDir: modsDir,
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/server/stats", nil)
	rec2 := httptest.NewRecorder()
	pRunning.serverStats(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("running status = %d", rec2.Code)
	}
	var resp2 serverStatsResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatal(err)
	}
	if !resp2.PlayersAvailable || resp2.PlayersSource != "bridge" || len(resp2.Players) != 2 {
		t.Fatalf("unexpected players: avail=%v src=%s len=%d", resp2.PlayersAvailable, resp2.PlayersSource, len(resp2.Players))
	}
	// Sorted: Survivor (team 2) before Spectator (team 1).
	if resp2.Players[0].Name != "Alice" || resp2.Players[0].Ping != 33 || resp2.Players[0].Connected != "10:00" {
		t.Fatalf("expected Alice enriched first, got %+v", resp2.Players[0])
	}
	if resp2.Players[1].Name != "Spec" || resp2.Players[1].TeamName != "Spectator" || resp2.Players[1].Ping != 44 {
		t.Fatalf("expected Spec second, got %+v", resp2.Players[1])
	}
	if !resp2.Totals.Available || resp2.Totals.TrackedPlayers != 1 || resp2.Totals.TotalPoints != 50 {
		t.Fatalf("unexpected totals: %+v", resp2.Totals)
	}
	if resp2.Config.Difficulty != "Impossible" || resp2.Config.GameTypes != "coop" || resp2.Config.Bridge != "ready" {
		t.Fatalf("unexpected config: %+v", resp2.Config)
	}
	if !resp2.Mods.Available || resp2.Mods.EnabledAddons != 2 || resp2.Mods.TotalAddons != 2 || resp2.Mods.EnabledPlugins != 1 || resp2.Mods.TotalPlugins != 1 {
		t.Fatalf("unexpected mods: %+v", resp2.Mods)
	}

	// 3. RCON-only fallback when INSTALL_SOURCEMOD=false
	t.Setenv("INSTALL_SOURCEMOD", "false")
	req3 := httptest.NewRequest(http.MethodGet, "/api/server/stats", nil)
	rec3 := httptest.NewRecorder()
	pRunning.serverStats(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("rcon fallback status = %d", rec3.Code)
	}
	var resp3 serverStatsResponse
	if err := json.Unmarshal(rec3.Body.Bytes(), &resp3); err != nil {
		t.Fatal(err)
	}
	if !resp3.PlayersAvailable || resp3.PlayersSource != "rcon" || len(resp3.Players) != 2 {
		t.Fatalf("expected rcon fallback, got %+v", resp3)
	}
}
