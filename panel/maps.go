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

type mapItem struct {
	Name   string `json:"name"`
	Source string `json:"source"`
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
	add := func(name, source string) {
		if validMapName(name) {
			key := strings.ToLower(name)
			if _, exists := catalog[key]; !exists {
				catalog[key] = mapItem{Name: name, Source: source}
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
				add(name, source)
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
			add(name, entry.Name())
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
