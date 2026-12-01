// Package mapfile validates map names and reads map entries from VPK directories.
package mapfile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

const maxVPKTree = 8 << 20

var errInvalidVPK = errors.New("invalid or oversized VPK directory")

// ValidName reports whether a map name is safe to use in game commands and paths.
func ValidName(name string) bool {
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

// VPKMaps reads the map names from a VPK directory.
func VPKMaps(file io.Reader) ([]string, error) {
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
				if isMap && ValidName(string(name)) {
					maps = append(maps, string(name))
				}
			}
		}
	}
}
