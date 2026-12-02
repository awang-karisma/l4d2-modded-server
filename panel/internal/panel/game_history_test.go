package panel

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
)

func TestGameHistoryMapRunsAndLegacyRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.db")
	store, err := openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	// Legacy sessions have no reliable shared map-instance identity.
	_, err = store.db.Exec(`INSERT INTO player_sessions (steam_id, map_name, started_at, ended_at, points, name) VALUES (76561198000000003, 'c1m1_hotel', 1, 2, 9, 'Legacy')`)
	if err != nil {
		t.Fatal(err)
	}
	// Hold the sole connection until both runs have been offered, so the writer
	// cannot drain them before the simulated child restart and counter reuse.
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	mapHex := hex.EncodeToString([]byte("c1m1_hotel"))
	alice := hex.EncodeToString([]byte("Alice"))
	bob := hex.EncodeToString([]byte("Bob"))
	store.offer("[L4D2STATS/2] mapstart 1 " + mapHex)
	store.offer("[L4D2STATS/2] seen 1 76561198000000001 " + alice)
	store.offer("[L4D2STATS/2] flush 1 76561198000000001 " + alice + " 0,1,1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0")
	store.offer("[L4D2STATS/2] seen 1 76561198000000002 " + bob)
	store.clearActiveSessions()
	store.offer("[L4D2STATS/2] mapstart 1 " + mapHex)
	store.offer("[L4D2STATS/2] seen 1 76561198000000001 " + alice)
	store.offer("[L4D2STATS/2] flush 1 76561198000000001 " + alice + " 1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,1")
	store.offer("[L4D2STATS/2] flush 1 76561198000000001 " + alice + " 1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0")
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := store.close(); err != nil {
		t.Fatal(err)
	}
	store, err = openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	ctx := context.Background()
	games, err := store.gameSessions(ctx, 10, 0)
	if err != nil || len(games) != 2 {
		t.Fatalf("games = %+v, err = %v", games, err)
	}
	if games[0].ID <= games[1].ID || games[0].PlayerCount != 1 || games[1].PlayerCount != 2 || games[0].Campaign != "Dead Center" || games[1].EndedAt == 0 || games[0].EndedAt != 0 {
		t.Fatalf("unexpected sessions: %+v", games)
	}
	firstPage, err := store.gameSessions(ctx, 1, 1)
	if err != nil || len(firstPage) != 1 || firstPage[0].ID != games[1].ID {
		t.Fatalf("page = %+v, err = %v", firstPage, err)
	}
	_, newer, err := store.gameSessionDetails(ctx, games[0].ID)
	if err != nil || len(newer) != 1 || newer[0].Name != "Alice" || newer[0].Points != 27 || newer[0].Campaigns != 1 {
		t.Fatalf("newer players = %+v, err = %v", newer, err)
	}
	_, older, err := store.gameSessionDetails(ctx, games[1].ID)
	if err != nil || len(older) != 2 || older[0].Name != "Alice" || older[0].Points != 6 || older[1].Name != "Bob" {
		t.Fatalf("older players = %+v, err = %v", older, err)
	}
	_, _, err = store.gameSessionDetails(ctx, -1)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing game: %v", err)
	}
	filtered, err := store.filteredRankings(ctx, 0, "c1m1_hotel")
	if err != nil || len(filtered) != 3 {
		t.Fatalf("legacy filtering = %+v, err = %v", filtered, err)
	}
}

func TestGameHistoryRollbackAndCustomMap(t *testing.T) {
	store, err := openStats(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	_, err = store.db.Exec(`CREATE TRIGGER fail_session BEFORE INSERT ON player_sessions BEGIN SELECT RAISE(FAIL, 'test failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	run := &mapRun{counter: 1, mapName: "custom_map", startedAt: 123}
	events := []statEvent{{id: 76561198000000001, name: "Alice", run: run}}
	if err := store.writeBatch(events); err == nil || run.id.Load() != 0 {
		t.Fatalf("failed transaction err = %v, run id = %d", err, run.id.Load())
	}
	if _, err := store.db.Exec(`DROP TRIGGER fail_session`); err != nil {
		t.Fatal(err)
	}
	if err := store.writeBatch(events); err != nil {
		t.Fatal(err)
	}
	games, err := store.gameSessions(context.Background(), 10, 0)
	if err != nil || len(games) != 1 || games[0].MapName != "custom_map" || games[0].Campaign != "" || games[0].StartedAt != 123 || games[0].PlayerCount != 1 {
		t.Fatalf("custom game = %+v, err = %v", games, err)
	}
}

func TestGameHistoryMapEndAndDurationStates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.db")
	store, err := openStats(path)
	if err != nil {
		t.Fatal(err)
	}

	if ev, ok := parseStat("[L4D2STATS/2] mapend 3"); !ok || !ev.isMapEnd || ev.sessionCounter != 3 {
		t.Fatalf("mapend parse = %+v, ok = %v", ev, ok)
	}
	for _, bad := range []string{
		"[L4D2STATS/2] mapend 0",
		"[L4D2STATS/2] mapend -1",
		"[L4D2STATS/2] mapend 1 extra",
		"[L4D2STATS/2] mapstart 1",
	} {
		if ev, ok := parseStat(bad); ok {
			t.Fatalf("expected %q to fail, got %+v", bad, ev)
		}
	}

	mapHex := hex.EncodeToString([]byte("c1m1_hotel"))
	alice := hex.EncodeToString([]byte("Alice"))
	// Empty mapstart -> mapend must not insert a game_sessions row.
	store.offer("[L4D2STATS/2] mapstart 1 " + mapHex)
	store.offer("[L4D2STATS/2] mapend 1")

	// Run with mapstart -> seen -> mapend records ended_at.
	store.offer("[L4D2STATS/2] mapstart 2 " + mapHex)
	store.offer("[L4D2STATS/2] seen 2 76561198000000001 " + alice)
	store.offer("[L4D2STATS/2] mapend 2")

	// Run left open when a new mapstart arrives closes the previous run and keeps the new one active.
	store.offer("[L4D2STATS/2] mapstart 3 " + mapHex)
	store.offer("[L4D2STATS/2] seen 3 76561198000000001 " + alice)
	store.offer("[L4D2STATS/2] mapstart 4 " + mapHex)
	store.offer("[L4D2STATS/2] seen 4 76561198000000001 " + alice)

	if err := store.close(); err != nil {
		t.Fatal(err)
	}
	store, err = openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()

	// Live active run in memory.
	store.offer("[L4D2STATS/2] mapstart 1 " + mapHex)
	store.offer("[L4D2STATS/2] seen 1 76561198000000001 " + alice)

	// Reopen via flush to ensure writeLoop committed the active run before querying.
	if err := store.writeBatch([]statEvent{{id: 76561198000000001, name: "Alice", run: store.currentRun}}); err != nil {
		t.Fatal(err)
	}

	games, err := store.gameSessions(context.Background(), 10, 0)
	if err != nil || len(games) != 4 {
		t.Fatalf("games = %+v, err = %v", games, err)
	}
	if !games[0].Active || games[0].EndedAt != 0 {
		t.Fatalf("expected newest game to be active without ended_at: %+v", games[0])
	}
	if games[1].Active || games[1].EndedAt != 0 {
		t.Fatalf("expected un-ended previous DB run to be inactive without ended_at: %+v", games[1])
	}
	if games[2].EndedAt == 0 || games[3].EndedAt == 0 {
		t.Fatalf("expected mapstart-replaced and mapend-closed runs to have ended_at: %+v", games[2:])
	}
	detail, _, err := store.gameSessionDetails(context.Background(), games[0].ID)
	if err != nil || !detail.Active || detail.EndedAt != 0 {
		t.Fatalf("active detail = %+v, err = %v", detail, err)
	}
}

func TestGameHistoryMigratesMissingEndedAt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DROP TABLE game_sessions; CREATE TABLE game_sessions (id INTEGER PRIMARY KEY, map_name TEXT NOT NULL, map_id INTEGER REFERENCES campaign_maps(id), started_at INTEGER NOT NULL); INSERT INTO game_sessions (id, map_name, started_at) VALUES (1, 'c1m1_hotel', 100); INSERT INTO player_sessions (game_session_id, steam_id, map_name, started_at, ended_at, name) VALUES (1, 76561198000000001, 'c1m1_hotel', 100, 175, 'Alice');`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	raw.Close()

	migrated, err := openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.close()
	hasCol, err := tableHasColumn(migrated.db, "game_sessions", "ended_at")
	if err != nil || !hasCol {
		t.Fatalf("ended_at column missing after migration: hasCol=%v err=%v", hasCol, err)
	}
	games, err := migrated.gameSessions(context.Background(), 10, 0)
	if err != nil || len(games) != 1 || games[0].EndedAt != 0 || games[0].LastActivity != 175 {
		t.Fatalf("migrated games = %+v, err = %v", games, err)
	}
}
