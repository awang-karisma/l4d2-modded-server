package panel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"l4d2panel/internal/mapfile"
)

// Official map names are recognized only in the game's loose map directories.
// Other loose maps may have been installed manually and are not necessarily Valve content.
var builtinMaps = func() map[string]struct{} {
	maps := make(map[string]struct{})
	for _, campaign := range l4d2Campaigns {
		for _, name := range campaign.maps {
			maps[name] = struct{}{}
		}
	}
	return maps
}()

type mapItem struct {
	Name          string `json:"name"`
	Source        string `json:"source"`
	Category      string `json:"category"`
	WorkshopTitle string `json:"workshop_title,omitempty"`
}

func listMaps(gameDir string) ([]mapItem, error) {
	catalog := make(map[string]mapItem)
	add := func(name, source, category string) {
		if mapfile.ValidName(name) {
			key := strings.ToLower(name)
			if _, exists := catalog[key]; !exists {
				catalog[key] = mapItem{Name: name, Source: source, Category: category}
			}
		}
	}
	addLoose := func(dir, source string) error {
		entries, err := readDir(filepath.Join(dir, "maps"))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if name, ok := strings.CutSuffix(entry.Name(), ".bsp"); ok && entry.Type().IsRegular() {
				category := "other"
				if _, ok := builtinMaps[strings.ToLower(name)]; ok {
					category = "builtin"
				}
				add(name, source, category)
			}
		}
		return nil
	}
	parent := filepath.Dir(gameDir)
	if err := addLoose(filepath.Join(parent, "update"), "update"); err != nil {
		return nil, err
	}
	entries, err := readDir(parent)
	if err != nil {
		return nil, err
	}
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "left4dead2_dlc") {
			if err := addLoose(filepath.Join(parent, entry.Name()), entry.Name()); err != nil {
				return nil, err
			}
		}
	}
	if err := addLoose(gameDir, "base game"); err != nil {
		return nil, err
	}
	// A user VPK is available only at its installed path after startup prep.
	addons := filepath.Join(gameDir, modSpecs[0].installed)
	entries, err = readDir(addons)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !validModName(name, modSpecs[0].extension) {
			continue
		}
		path := filepath.Join(addons, name)
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		names, err := mapfile.VPKMaps(file)
		file.Close()
		if err != nil {
			continue // Other maps remain available if an add-on directory is invalid.
		}
		for _, name := range names {
			add(name, entry.Name(), "downloaded")
		}
	}
	maps := make([]mapItem, 0, len(catalog))
	for _, item := range catalog {
		maps = append(maps, item)
	}
	slices.SortFunc(maps, func(a, b mapItem) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return maps, nil
}
