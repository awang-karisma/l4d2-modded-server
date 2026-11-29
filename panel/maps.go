package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxVPKTree = 8 << 20

var errInvalidVPK = errors.New("invalid or oversized VPK directory")

// Official map names are recognized only in the game's loose map directories.
// Other loose maps may have been installed manually and are not necessarily Valve content.
var builtinMaps = map[string]struct{}{
	"c1m1_hotel": {}, "c1m2_streets": {}, "c1m3_mall": {}, "c1m4_atrium": {},
	"c2m1_highway": {}, "c2m2_fairgrounds": {}, "c2m3_coaster": {}, "c2m4_barns": {}, "c2m5_concert": {},
	"c3m1_plankcountry": {}, "c3m2_swamp": {}, "c3m3_shantytown": {}, "c3m4_plantation": {},
	"c4m1_milltown_a": {}, "c4m2_sugarmill_a": {}, "c4m3_sugarmill_b": {}, "c4m4_milltown_b": {}, "c4m5_milltown_escape": {},
	"c5m1_waterfront": {}, "c5m2_park": {}, "c5m3_cemetery": {}, "c5m4_quarter": {}, "c5m5_bridge": {},
	"c6m1_riverbank": {}, "c6m2_bedlam": {}, "c6m3_port": {},
	"c7m1_docks": {}, "c7m2_barge": {}, "c7m3_port": {},
	"c8m1_apartment": {}, "c8m2_subway": {}, "c8m3_sewers": {}, "c8m4_interior": {}, "c8m5_rooftop": {},
	"c9m1_alleys": {}, "c9m2_lots": {},
	"c10m1_caves": {}, "c10m2_drainage": {}, "c10m3_ranchhouse": {}, "c10m4_mainstreet": {}, "c10m5_houseboat": {},
	"c11m1_greenhouse": {}, "c11m2_offices": {}, "c11m3_garage": {}, "c11m4_terminal": {}, "c11m5_runway": {},
	"c12m1_hilltop": {}, "c12m2_traintunnel": {}, "c12m3_bridge": {}, "c12m4_barn": {}, "c12m5_cornfield": {},
	"c13m1_alpinecreek": {}, "c13m2_southpinestream": {}, "c13m3_memorialbridge": {}, "c13m4_cutthroatcreek": {},
	"c14m1_junkyard": {}, "c14m2_lighthouse": {},
}

type mapItem struct {
	Name          string `json:"name"`
	Source        string `json:"source"`
	Category      string `json:"category"`
	WorkshopTitle string `json:"workshop_title,omitempty"`
}

func validMapName(name string) bool {
	if len(name) == 0 || len(name) > 127 {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func listMaps(gameDir string) ([]mapItem, error) {
	catalog := make(map[string]mapItem)
	add := func(name, source, category string) {
		if validMapName(name) {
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
		names, err := vpkMaps(file)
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

func vpkMaps(file io.Reader) ([]string, error) {
	var header [28]byte
	if _, err := io.ReadFull(file, header[:12]); err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint32(header[:4]) != 0x55aa1234 {
		return nil, errInvalidVPK
	}
	switch binary.LittleEndian.Uint32(header[4:8]) {
	case 1:
	case 2:
		if _, err := io.ReadFull(file, header[12:]); err != nil {
			return nil, err
		}
	default:
		return nil, errInvalidVPK
	}
	size := binary.LittleEndian.Uint32(header[8:12])
	if size == 0 || size > maxVPKTree {
		return nil, errInvalidVPK
	}
	tree := make([]byte, size)
	if _, err := io.ReadFull(file, tree); err != nil {
		return nil, err
	}
	return parseVPKTree(tree)
}

func parseVPKTree(tree []byte) ([]string, error) {
	var maps []string
	readString := func() []byte {
		i := bytes.IndexByte(tree, 0)
		if i < 0 {
			return nil
		}
		token := tree[:i]
		tree = tree[i+1:]
		return token
	}
	for {
		extension := readString()
		if extension == nil {
			return nil, errInvalidVPK
		}
		if len(extension) == 0 {
			if len(tree) != 0 {
				return nil, errInvalidVPK
			}
			return maps, nil
		}
		for {
			path := readString()
			if path == nil {
				return nil, errInvalidVPK
			}
			if len(path) == 0 {
				break
			}
			isMap := bytes.EqualFold(extension, []byte("bsp")) && bytes.EqualFold(path, []byte("maps"))
			for {
				name := readString()
				if name == nil {
					return nil, errInvalidVPK
				}
				if len(name) == 0 {
					break
				}
				const recordSize = 18
				if len(tree) < recordSize || binary.LittleEndian.Uint16(tree[16:18]) != 0xffff {
					return nil, errInvalidVPK
				}
				preload := int(binary.LittleEndian.Uint16(tree[4:6]))
				if len(tree) < recordSize+preload {
					return nil, errInvalidVPK
				}
				tree = tree[recordSize+preload:]
				if isMap && validMapName(string(name)) {
					maps = append(maps, string(name))
				}
			}
		}
	}
}
