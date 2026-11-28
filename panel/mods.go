package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type modSpec struct {
	kind, extension, managed, installed string
}

var modSpecs = [...]modSpec{
	{"vpk", ".vpk", "addons", "addons"},
	{"smx", ".smx", "sourcemod/plugins", "addons/sourcemod/plugins"},
}

type modItem struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Managed bool   `json:"managed"`
	path    string
}

func validModName(name, extension string) bool {
	return len(name) > len(extension) && len(name) <= 255 && strings.HasSuffix(name, extension) &&
		!strings.ContainsAny(name, `/\`) && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func readDir(path string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

func listMods(gameDir, modsDir string, specs []modSpec) ([]modItem, error) {
	mods := make([]modItem, 0)
	for _, spec := range specs {
		seen := make(map[string]bool)
		for _, managed := range []bool{true, false} {
			base := filepath.Join(gameDir, spec.installed)
			if managed {
				base = filepath.Join(modsDir, spec.managed)
			}
			for _, enabled := range []bool{true, false} {
				dir := base
				if !enabled {
					dir = filepath.Join(base, "disabled")
				}
				entries, err := readDir(dir)
				if err != nil {
					return nil, err
				}
				for _, entry := range entries {
					name := entry.Name()
					if seen[name] || !validModName(name, spec.extension) {
						continue
					}
					path := filepath.Join(dir, name)
					regular := entry.Type().IsRegular()
					if !managed && entry.Type()&os.ModeSymlink != 0 {
						info, err := os.Stat(path)
						regular = err == nil && info.Mode().IsRegular()
					}
					if regular {
						mods = append(mods, modItem{Kind: spec.kind, Name: name, Enabled: enabled, Managed: managed, path: path})
						seen[name] = true
					}
				}
			}
		}
	}
	slices.SortFunc(mods, func(a, b modItem) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return mods, nil
}

var (
	errInvalidMod  = errors.New("invalid mod kind or filename")
	errUnknownMod  = errors.New("no matching regular managed mod")
	errModConflict = errors.New("both active and disabled paths are occupied; resolve the duplicate on disk")
)

func toggleMod(modsDir, kind, name string, enabled bool) (bool, error) {
	var spec modSpec
	for _, candidate := range modSpecs {
		if candidate.kind == kind {
			spec = candidate
			break
		}
	}
	if spec == (modSpec{}) || !validModName(name, spec.extension) {
		return false, errInvalidMod
	}
	root, err := os.OpenRoot(modsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, errUnknownMod
	}
	if err != nil {
		return false, err
	}
	defer root.Close()
	var dir string
	for component := range strings.SplitSeq(spec.managed, "/") {
		dir = filepath.Join(dir, component)
		info, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
			return false, errUnknownMod
		}
		if err != nil {
			return false, err
		}
	}
	disabled := filepath.Join(dir, "disabled")
	info, err := root.Lstat(disabled)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return false, err
	case !info.IsDir():
		return false, fmt.Errorf("disabled mod path is not a directory")
	}
	from, to := dir, disabled
	if enabled {
		from, to = to, from
	}
	source, err := root.Lstat(filepath.Join(from, name))
	if errors.Is(err, fs.ErrNotExist) {
		current, err := root.Lstat(filepath.Join(to, name))
		if err == nil && current.Mode().IsRegular() {
			return false, nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return false, errUnknownMod
	}
	if err != nil {
		return false, err
	}
	if !source.Mode().IsRegular() {
		return false, errUnknownMod
	}
	if !enabled {
		if err := root.Mkdir(disabled, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
	}
	src, err := root.Open(from)
	if err != nil {
		return false, err
	}
	defer src.Close()
	dst, err := root.Open(to)
	if err != nil {
		return false, err
	}
	defer dst.Close()
	if err := unix.Renameat2(int(src.Fd()), name, int(dst.Fd()), name, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, errModConflict
		}
		return false, err
	}
	return true, nil
}
