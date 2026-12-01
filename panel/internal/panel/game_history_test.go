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
	if games[0].ID <= games[1].ID || games[0].PlayerCount != 1 || games[1].PlayerCount != 2 || games[0].Campaign != "Dead Center" {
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
	if err := store.writeBatch(events); err == nil || run.id != 0 {
		t.Fatalf("failed transaction err = %v, run id = %d", err, run.id)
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
