package main

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"testing"
)

func TestParseStatV2(t *testing.T) {
	mapHex := hex.EncodeToString([]byte("c1m1_hotel"))
	ev, ok := parseStat("[L4D2STATS/2] mapstart 3 " + mapHex)
	if !ok {
		t.Fatal("expected mapstart to parse")
	}
	if !ev.isMapStart || ev.sessionCounter != 3 || ev.mapName != "c1m1_hotel" {
		t.Fatalf("unexpected mapstart event: %+v", ev)
	}

	nameHex := hex.EncodeToString([]byte("Alice"))
	ev, ok = parseStat("[L4D2STATS/2] special 3 76561198000000001 " + nameHex + " 1")
	if !ok {
		t.Fatal("expected v2 stat to parse")
	}
	if ev.isMapStart || !ev.hasSession || ev.sessionCounter != 3 {
		t.Fatalf("unexpected v2 session fields: %+v", ev)
	}
	if ev.id != 76561198000000001 || ev.name != "Alice" || ev.special != 1 || ev.headshot != 1 || ev.points != 6 {
		t.Fatalf("unexpected v2 stat values: %+v", ev)
	}
}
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
	store.offer("[L4D2STATS/2] special 1 76561198000000001 " + aliceHex + " 1")
	store.offer("[L4D2STATS/2] common 1 76561198000000002 " + bobHex + " 0")

	store.offer("[L4D2STATS/2] mapstart 2 " + hex.EncodeToString([]byte("c2m1_highway")))
	store.offer("[L4D2STATS/2] finale 2 76561198000000002 " + bobHex + " 0")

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
