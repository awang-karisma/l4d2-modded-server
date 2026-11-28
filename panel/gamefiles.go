package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

func syncModLinks(game, mods *os.Root, modsDir string, spec modSpec, logs *logRing) error {
	if err := game.MkdirAll(spec.installed, 0755); err != nil {
		return err
	}
	var active []fs.DirEntry
	if hasMods, err := optionalDir(mods, spec.managed); err != nil {
		return err
	} else if hasMods {
		active, err = fs.ReadDir(mods.FS(), spec.managed)
		if err != nil {
			return err
		}
	}
	wanted := make(map[string]bool)
	for _, entry := range active {
		if entry.Type().IsRegular() && validModName(entry.Name(), spec.extension) {
			wanted[entry.Name()] = true
		}
	}
	src := filepath.Join(modsDir, spec.managed)
	installed, err := fs.ReadDir(game.FS(), spec.installed)
	if err != nil {
		return err
	}
	for _, entry := range installed {
		name := entry.Name()
		if !validModName(name, spec.extension) {
			continue
		}
		dst := filepath.Join(spec.installed, name)
		if entry.Type()&os.ModeSymlink != 0 {
			target, err := game.Readlink(dst)
			if err != nil {
				return err
			}
			if filepath.Clean(target) == filepath.Join(src, name) {
				if !wanted[name] {
					if err := game.Remove(dst); err != nil {
						return err
					}
				}
				delete(wanted, name)
				continue
			}
		}
		if wanted[name] {
			logs.add(fmt.Sprintf("[panel] Skipped %s %s: installed destination already exists", spec.kind, name))
			delete(wanted, name)
		}
	}
	for _, entry := range active {
		name := entry.Name()
		if wanted[name] {
			if err := game.Symlink(filepath.Join(src, name), filepath.Join(spec.installed, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func overlay(source *os.Root, from string, target *os.Root, to string, sourceMod bool) error {
	if exists, err := optionalDir(source, from); err != nil || !exists {
		return err
	}
	return fs.WalkDir(source.FS(), from, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(name, from+"/")
		if sourceMod && rel == "plugins/disabled" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || entry.Name() == ".gitkeep" || entry.Name() == "README.md" {
			return nil
		}
		if sourceMod && filepath.Dir(rel) == "plugins" && strings.HasSuffix(rel, modSpecs[1].extension) {
			return nil // Top-level plugins are installed only by syncModLinks.
		}
		return syncPrimary(source, name, target, filepath.Join(to, rel), false)
	})
}

func syncPrimary(source *os.Root, name string, target *os.Root, dest string, nonEmpty bool) error {
	info, err := optionalRegular(source, name)
	if err != nil || info == nil || nonEmpty && info.Size() == 0 {
		return err
	}
	file, err := source.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	return replaceGameFile(target, dest, info.Mode().Perm(), file)
}

func optionalRegular(root *os.Root, name string) (fs.FileInfo, error) {
	if root == nil {
		return nil, nil
	}
	info, err := root.Stat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil, nil
	}
	return info, err
}

func replaceGameFile(root *os.Root, name string, mode fs.FileMode, content io.Reader) error {
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return err
	}
	switch info, err := root.Lstat(name); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("refusing to replace non-regular game file %s", name)
	}
	// Rename rather than truncate, so a failed copy or a hard link can't damage another file.
	tmp := filepath.Join(dir, ".panel-"+rand.Text())
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, copyErr := io.Copy(file, content)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

// Don't let an environment value terminate a quoted Source or SourceMod field.
var cvarSanitizer = strings.NewReplacer("\r", "", "\n", "", "\x00", "", `"`, "'", `\`, "/")

func writeEnvConfig(game *os.Root) error {
	var cfg strings.Builder
	cfg.WriteString("// Auto-generated on server start from environment variables.\n")
	for _, item := range []struct{ env, cvar string }{
		{"HOSTNAME", "hostname"},
		{"RCON_PASSWORD", "rcon_password"},
		{"SV_PASSWORD", "sv_password"},
		{"SV_REGION", "sv_region"},
		{"SV_STEAMGROUP", "sv_steamgroup"},
		{"SV_STEAMGROUP_EXCLUSIVE", "sv_steamgroup_exclusive"},
		{"Z_DIFFICULTY", "z_difficulty"},
		{"SV_GAMETYPES", "sv_gametypes"},
	} {
		if value := os.Getenv(item.env); value != "" {
			fmt.Fprintf(&cfg, "%s \"%s\"\n", item.cvar, cvarSanitizer.Replace(value))
		}
	}
	return replaceGameFile(game, "cfg/env_overrides.cfg", 0600, strings.NewReader(cfg.String()))
}

const adminMarker = " // l4d2-panel: generated from SM_ADMINS"

func syncAdmins(config, game *os.Root, configDir string) error {
	if exists, err := optionalDir(game, configDir); err != nil || !exists {
		return err
	}
	const adminsFile = "admins_simple.ini"
	dest := filepath.Join(configDir, adminsFile)
	src, path := config, adminsFile
	info, err := optionalRegular(src, path)
	if err != nil {
		return err
	}
	template := info != nil
	if !template {
		src, path = game, dest
		info, err = optionalRegular(src, path)
		if err != nil {
			return err
		}
	}
	mode := fs.FileMode(0644)
	var original string
	if info != nil {
		body, err := src.ReadFile(path)
		if err != nil {
			return err
		}
		original = string(body)
		mode = info.Mode().Perm()
	}
	var result strings.Builder
	seen := make(map[string]bool)
	for line := range strings.SplitAfterSeq(original, "\n") {
		clean := strings.TrimSpace(line)
		if clean != "" && !strings.HasPrefix(clean, "//") {
			if head, ok := strings.CutPrefix(clean, `"`); ok {
				if id, _, found := strings.Cut(head, `"`); found {
					if !template && strings.HasSuffix(clean, `"99:z"`+adminMarker) {
						continue
					}
					seen[id] = true
				}
			} else {
				key, _, _ := strings.Cut(clean, "\t")
				key, _, _ = strings.Cut(key, " ")
				seen[key] = true
			}
		}
		result.WriteString(line)
	}
	for _, raw := range strings.FieldsFunc(os.Getenv("SM_ADMINS"), func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		id := cvarSanitizer.Replace(raw)
		if id == "" || seen[id] {
			continue
		}
		if s := result.String(); len(s) > 0 && s[len(s)-1] != '\n' {
			result.WriteByte('\n')
		}
		fmt.Fprintf(&result, `"%s" "99:z"%s`+"\n", id, adminMarker)
		seen[id] = true
	}
	if !template && result.String() == original {
		return nil
	}
	return replaceGameFile(game, dest, mode, strings.NewReader(result.String()))
}
