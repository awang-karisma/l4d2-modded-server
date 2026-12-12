package panel

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// nativeAddons contains paths relative to the game's addons directory. It is
// separate from the VPK and SourceMod overlays, which have their own owners.
const nativeAddons = "native-addons"

func validNativeAddonPath(name string) bool {
	if !validPluginPath(name) || path.Dir(name) == "." && strings.EqualFold(path.Ext(name), ".vpk") {
		return false
	}
	return !(path.Dir(name) == "sourcemod/plugins" && strings.EqualFold(path.Ext(name), ".smx"))
}

func nativeAddonFiles(mods *os.Root) ([]pluginWorkspaceEntry, error) {
	files := []pluginWorkspaceEntry{}
	if mods == nil {
		return files, nil
	}
	exists, err := optionalDir(mods, nativeAddons)
	if err != nil || !exists {
		return files, err
	}
	err = fs.WalkDir(mods.FS(), nativeAddons, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == nativeAddons || entry.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(name, nativeAddons+"/")
		if !entry.Type().IsRegular() || !validNativeAddonPath(rel) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files = append(files, pluginWorkspaceEntry{Path: rel, Size: info.Size()})
		return nil
	})
	return files, err
}

// Only links pointing to the corresponding managed path are ours to remove.
func syncNativeAddons(game, mods *os.Root, modsDir string, logs *logRing) error {
	files, err := nativeAddonFiles(mods)
	if err != nil {
		return err
	}
	wanted := make(map[string]bool, len(files))
	source := filepath.Join(modsDir, nativeAddons)
	for _, file := range files {
		if strings.HasPrefix(file.Path, "sourcemod/") && mods != nil {
			if info, err := mods.Lstat(file.Path); err == nil && info.Mode().IsRegular() {
				logs.add(fmt.Sprintf("[panel] Skipped native addon %s: SourceMod overlay owns the path", file.Path))
				continue
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		wanted[file.Path] = true
	}
	if err := game.MkdirAll("addons", 0755); err != nil {
		return err
	}
	err = fs.WalkDir(game.FS(), "addons", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink == 0 {
			return nil
		}
		rel := strings.TrimPrefix(name, "addons/")
		target, err := game.Readlink(name)
		if err != nil {
			return err
		}
		if filepath.Clean(target) != filepath.Join(source, filepath.FromSlash(rel)) {
			return nil
		}
		if !wanted[rel] {
			return game.Remove(name)
		}
		delete(wanted, rel)
		return nil
	})
	if err != nil {
		return err
	}
	for _, file := range files {
		if !wanted[file.Path] {
			continue
		}
		dest := path.Join("addons", file.Path)
		if err := checkPluginPath(game, dest, true); err != nil {
			logs.add(fmt.Sprintf("[panel] Skipped native addon %s: unsafe or conflicting destination", file.Path))
			continue
		}
		if _, err := game.Lstat(dest); err == nil {
			logs.add(fmt.Sprintf("[panel] Skipped native addon %s: installed destination already exists", file.Path))
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := game.Symlink(filepath.Join(source, filepath.FromSlash(file.Path)), dest); err != nil {
			return err
		}
	}
	return nil
}

func (p *panel) nativeAddonList(w http.ResponseWriter, r *http.Request) {
	root, err := openPluginRoot(p.modsDir)
	if err != nil {
		pluginError(w, err)
		return
	}
	defer root.Close()
	files, err := nativeAddonFiles(root)
	if err != nil {
		pluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Files []pluginWorkspaceEntry `json:"files"`
	}{files})
}

func (p *panel) nativeAddonInstall(w http.ResponseWriter, r *http.Request) {
	files, ok := decodePluginFiles(w, r)
	if !ok {
		return
	}
	for _, file := range files {
		if !validNativeAddonPath(file.Path) {
			writeError(w, http.StatusBadRequest, "invalid native addon path")
			return
		}
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	root, err := openPluginRoot(p.modsDir)
	if err != nil {
		pluginError(w, err)
		return
	}
	defer root.Close()
	for _, file := range files {
		if err := checkPluginPath(root, path.Join(nativeAddons, file.Path), true); err != nil {
			pluginError(w, err)
			return
		}
	}
	for _, file := range files {
		if err := atomicPluginWrite(root, path.Join(nativeAddons, file.Path), file.Content); err != nil {
			pluginError(w, err)
			return
		}
		p.pending = true
	}
	if p.game != nil {
		p.game.broadcastMods()
	}
	writeJSON(w, http.StatusOK, struct {
		Files int `json:"files"`
	}{len(files)})
}

func (p *panel) nativeAddonRemove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if !validNativeAddonPath(body.Path) {
		writeError(w, http.StatusBadRequest, "invalid native addon path")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	root, err := openPluginRoot(p.modsDir)
	if err != nil {
		pluginError(w, err)
		return
	}
	defer root.Close()
	name := path.Join(nativeAddons, body.Path)
	if err := checkPluginPath(root, name, false); errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "managed addon not found")
		return
	} else if err != nil {
		pluginError(w, err)
		return
	}
	if err := root.Remove(name); errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "managed addon not found")
		return
	} else if err != nil {
		pluginError(w, err)
		return
	}
	p.pending = true
	if p.game != nil {
		p.game.broadcastMods()
	}
	w.WriteHeader(http.StatusNoContent)
}
