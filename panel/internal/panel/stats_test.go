package panel

import (
	"context"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"testing"
)

func TestStatsSessionsAndFiltering(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "stats.db")
	store, err := openStats(dbPath)
	if err != nil {
		t.Fatalf("openStats: %v", err)
	}

	ctx := context.Background()
	campaigns, err := store.campaigns(ctx)
	if err != nil {
		t.Fatalf("campaigns: %v", err)
	}
	if len(campaigns) != len(l4d2Campaigns) {
		t.Fatalf("expected %d campaigns, got %d", len(l4d2Campaigns), len(campaigns))
	}

	aliceHex := hex.EncodeToString([]byte("Alice"))
	bobHex := hex.EncodeToString([]byte("Bob"))

	store.offer("[L4D2STATS/2] mapstart 1 " + hex.EncodeToString([]byte("c1m1_hotel")))
	store.offer("[L4D2STATS/2] flush 1 76561198000000001 " + aliceHex + " 0,1,1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0")
	store.offer("[L4D2STATS/2] flush 1 76561198000000002 " + bobHex + " 1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0")

	store.offer("[L4D2STATS/2] mapstart 2 " + hex.EncodeToString([]byte("c2m1_highway")))
	store.offer("[L4D2STATS/2] flush 2 76561198000000002 " + bobHex + " 0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,1")
	if err := store.close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	store, err = openStats(dbPath)
	if err != nil {
		t.Fatalf("reopen stats: %v", err)
	}
	defer store.close()

	all, err := store.rankings(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("rankings: err=%v len=%d", err, len(all))
	}
	if all[0].Name != "Bob" || all[0].Points != 26 {
		t.Fatalf("expected Bob first with 26 points, got %+v", all[0])
	}

	byMap, err := store.filteredRankings(ctx, 0, "c1m1_hotel")
	if err != nil || len(byMap) != 2 {
		t.Fatalf("filteredRankings by map: err=%v len=%d", err, len(byMap))
	}
	if byMap[0].Name != "Alice" || byMap[0].Points != 6 {
		t.Fatalf("expected Alice first on c1m1_hotel with 6 points, got %+v", byMap[0])
	}

	byCampaign, err := store.filteredRankings(ctx, campaigns[1].ID, "")
	if err != nil || len(byCampaign) != 1 {
		t.Fatalf("filteredRankings by campaign: err=%v len=%d", err, len(byCampaign))
	}
	if byCampaign[0].Name != "Bob" || byCampaign[0].Points != 25 {
		t.Fatalf("expected Bob on Dark Carnival with 25 points, got %+v", byCampaign[0])
	}

	store.clearActiveSessions()
}

func TestFlushParsing(t *testing.T) {
	nameHex := hex.EncodeToString([]byte("Zoey"))
	// common,headshots,smoker,boomer,hunter,spitter,jockey,charger,tank,witch,medkits,pills,adrenaline,defibs,incaps,deaths,ff_damage,revives,finales
	line := "[L4D2STATS/2] flush 7 76561198000000001 " + nameHex + " 10,4,1,2,3,4,5,6,1,2,3,4,5,6,7,8,9,2,1"
	ev, ok := parseStat(line)
	if !ok {
		t.Fatal("expected flush to parse")
	}
	// special = 1+2+3+4+5+6+1+2 = 24
	// points = 10*1 + 4*1 + 24*5 + 2*5 + 1*25 = 10 + 4 + 120 + 10 + 25 = 169
	if ev.id != 76561198000000001 || ev.name != "Zoey" || ev.sessionCounter != 7 {
		t.Fatalf("unexpected flush identity/session: %+v", ev)
	}
	if ev.common != 10 || ev.headshot != 4 || ev.points != 169 ||
		ev.smoker != 1 || ev.boomer != 2 || ev.hunter != 3 || ev.spitter != 4 ||
		ev.jockey != 5 || ev.charger != 6 || ev.tank != 1 || ev.witch != 2 ||
		ev.medkits != 3 || ev.pills != 4 || ev.adrenaline != 5 || ev.defibs != 6 ||
		ev.incaps != 7 || ev.deaths != 8 || ev.ffDamage != 9 || ev.revive != 2 || ev.finale != 1 {
		t.Fatalf("unexpected flush stats: %+v", ev)
	}

	// Reject invalid CSV counts or negative values.
	if _, ok := parseStat("[L4D2STATS/2] flush 7 76561198000000001 " + nameHex + " 1,2,3"); ok {
		t.Fatal("expected short CSV to fail")
	}
	if _, ok := parseStat("[L4D2STATS/2] flush 7 76561198000000001 " + nameHex + " 1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,-1,0,0"); ok {
		t.Fatal("expected negative value to fail")
	}

	dbPath := filepath.Join(t.TempDir(), "flush.db")
	store, err := openStats(dbPath)
	if err != nil {
		t.Fatalf("openStats: %v", err)
	}
	store.offer("[L4D2STATS/2] mapstart 7 " + hex.EncodeToString([]byte("c1m1_hotel")))
	store.offer(line)
	store.offer("[L4D2STATS/2] flush 7 76561198000000001 " + nameHex + " 5,1,0,0,0,0,0,0,0,0,1,0,0,0,1,0,10,0,0")
	if err := store.close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	store, err = openStats(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer store.close()

	ctx := context.Background()
	all, err := store.rankings(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("rankings: err=%v len=%d", err, len(all))
	}
	got := all[0]
	if got.Points != 175 || got.Common != 15 || got.Headshots != 5 || got.Special != 24 ||
		got.Smoker != 1 || got.Boomer != 2 || got.Hunter != 3 || got.Spitter != 4 ||
		got.Jockey != 5 || got.Charger != 6 || got.Tank != 1 || got.Witch != 2 ||
		got.Medkits != 4 || got.Pills != 4 || got.Adrenaline != 5 || got.Defibs != 6 ||
		got.Incaps != 8 || got.Deaths != 8 || got.FFDamage != 19 || got.Revives != 2 || got.Campaigns != 1 {
		t.Fatalf("unexpected rankings row: %+v", got)
	}

	byMap, err := store.filteredRankings(ctx, 0, "c1m1_hotel")
	if err != nil || len(byMap) != 1 || byMap[0] != got {
		t.Fatalf("filteredRankings mismatch: err=%v got=%+v want=%+v", err, byMap, got)
	}

	totals, err := store.serverTotals(ctx)
	if err != nil {
		t.Fatalf("serverTotals: %v", err)
	}
	if totals.TotalPoints != 175 || totals.TotalTankKills != 1 || totals.TotalMedkits != 4 || totals.TotalFFDamage != 19 {
		t.Fatalf("unexpected serverTotals: %+v", totals)
	}
}

func TestStatProtocolCutover(t *testing.T) {
	for _, line := range []string{
		"[L4D2STATS/1] common 76561198000000001 5a6f6579 0",
		"[L4D2STATS/2] common 7 76561198000000001 5a6f6579 0",
		"[L4D2STATS/2] seen 7 76561198000000001 5a6f6579 1",
	} {
		if _, ok := parseStat(line); ok {
			t.Errorf("accepted obsolete protocol line %q", line)
		}
	}
	if ev, ok := parseStat("[L4D2STATS/2] seen 7 76561198000000001 5a6f6579"); !ok || ev.name != "Zoey" || ev.sessionCounter != 7 {
		t.Fatalf("valid seen event: %+v, %v", ev, ok)
	}
}

func TestStatsMigrationPreservesTotals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE players (
		steam_id INTEGER PRIMARY KEY, name TEXT NOT NULL, points INTEGER NOT NULL,
		common_kills INTEGER NOT NULL, special_kills INTEGER NOT NULL, headshots INTEGER NOT NULL,
		revives INTEGER NOT NULL, campaigns INTEGER NOT NULL
	); INSERT INTO players VALUES (76561198000000001, 'Zoey', 100, 20, 5, 10, 2, 1)`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	store.offer("[L4D2STATS/2] flush 1 76561198000000001 - 1,0,1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0")
	if err := store.close(); err != nil {
		t.Fatal(err)
	}
	store, err = openStats(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	players, err := store.rankings(context.Background())
	if err != nil || len(players) != 1 {
		t.Fatalf("rankings: %v, %+v", err, players)
	}
	p := players[0]
	if p.Name != "Zoey" || p.Points != 106 || p.Common != 21 || p.Special != 6 || p.Headshots != 10 || p.Revives != 2 || p.Campaigns != 1 || p.Smoker != 1 {
		t.Fatalf("migration lost or miscounted totals: %+v", p)
	}
}
