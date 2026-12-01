package panel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMapCategoriesAndDuplicatePrecedence(t *testing.T) {
	root := t.TempDir()
	game := filepath.Join(root, "left4dead2")
	for _, path := range []string{
		"left4dead2/maps/C1M1_HOTEL.bsp",
		"left4dead2/maps/custom_loose.bsp",
		"left4dead2_dlc2/maps/c6m1_riverbank.bsp",
		"update/maps/c14m2_lighthouse.bsp",
		"update/maps/C1M1_HOTEL.bsp",
	} {
		file(t, filepath.Join(root, path), nil, 0600)
	}
	for name, mapName := range map[string]string{
		"campaign.vpk":      "custom_vpk",
		"workshop-123.vpk":  "workshop_map",
		"duplicate.vpk":     "C1M1_HOTEL",
		"official_name.vpk": "c13m1_alpinecreek",
	} {
		file(t, filepath.Join(game, "addons", name), vpkFixture(mapName, 1), 0600)
	}
	file(t, filepath.Join(game, "addons", "disabled", "disabled.vpk"), vpkFixture("disabled_map", 1), 0600)
	if err := os.Symlink("campaign.vpk", filepath.Join(game, "addons", "linked.vpk")); err != nil {
		t.Fatal(err)
	}

	items, err := listMaps(game)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]mapItem{
		"C1M1_HOTEL":        {Name: "C1M1_HOTEL", Source: "update", Category: "builtin"},
		"c6m1_riverbank":    {Name: "c6m1_riverbank", Source: "left4dead2_dlc2", Category: "builtin"},
		"c14m2_lighthouse":  {Name: "c14m2_lighthouse", Source: "update", Category: "builtin"},
		"custom_loose":      {Name: "custom_loose", Source: "base game", Category: "other"},
		"custom_vpk":        {Name: "custom_vpk", Source: "campaign.vpk", Category: "downloaded"},
		"workshop_map":      {Name: "workshop_map", Source: "workshop-123.vpk", Category: "downloaded"},
		"c13m1_alpinecreek": {Name: "c13m1_alpinecreek", Source: "official_name.vpk", Category: "downloaded"},
	}
	if len(items) != len(want) {
		t.Fatalf("catalog has %d maps, want %d: %+v", len(items), len(want), items)
	}
	for _, item := range items {
		if expected, ok := want[item.Name]; !ok || item != expected {
			t.Errorf("unexpected map: %+v", item)
		}
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []struct {
		Name     string `json:"name"`
		Category string `json:"category"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, item := range decoded {
		if item.Category != want[item.Name].Category {
			t.Errorf("category missing from JSON for %s", item.Name)
		}
	}
}
