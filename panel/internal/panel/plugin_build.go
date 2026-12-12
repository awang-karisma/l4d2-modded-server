package panel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const pluginWorkspace = "sourcemod/scripting"
const maxPluginFile = 8 << 20
const maxPluginFiles = 256

type pluginUploadFile struct {
	Path    string `json:"path"`
	Content []byte `json:"content"`
}

type pluginWorkspaceEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

func validPluginPath(name string) bool {
	if !fs.ValidPath(name) || name == "." || len(name) > 512 || !utf8.ValidString(name) || strings.Contains(name, `\`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || len(part) > 255 {
			return false
		}
	}
	return true
}

func validWorkspacePath(name string) bool {
	return validPluginPath(name) && (strings.HasSuffix(name, ".sp") || strings.HasSuffix(name, ".inc"))
}

// checkPluginPath rejects symlinks and special files throughout the path. Root
// confines all operations to the persistent mods tree even if a path changes.
func checkPluginPath(root *os.Root, name string, createDirs bool) error {
	parts := strings.Split(name, "/")
	for i := range parts {
		part := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			if i == len(parts)-1 {
				return nil
			}
			if !createDirs {
				return err
			}
			if err := root.Mkdir(part, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			info, err = root.Lstat(part)
		}
		if err != nil {
			return err
		}
		if i < len(parts)-1 && !info.IsDir() || i == len(parts)-1 && !info.Mode().IsRegular() {
			return fmt.Errorf("unsafe path %q", part)
		}
	}
	return nil
}

func openPluginRoot(modsDir string) (*os.Root, error) {
	if err := os.MkdirAll(modsDir, 0755); err != nil {
		return nil, err
	}
	return os.OpenRoot(modsDir)
}

func atomicPluginWrite(root *os.Root, name string, data []byte) error {
	if err := checkPluginPath(root, name, true); err != nil {
		return err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(name), ".panel-"+hex.EncodeToString(random[:]))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

func (p *panel) pluginWorkspaceEntries(root *os.Root) ([]pluginWorkspaceEntry, error) {
	entries := make([]pluginWorkspaceEntry, 0)
	if err := checkPluginPath(root, pluginWorkspace+"/probe.sp", false); errors.Is(err, fs.ErrNotExist) {
		return entries, nil
	} else if err != nil {
		return nil, err
	}
	err := fs.WalkDir(root.FS(), pluginWorkspace, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(name, pluginWorkspace+"/")
		if !entry.Type().IsRegular() || !validWorkspacePath(rel) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		entries = append(entries, pluginWorkspaceEntry{Path: rel, Size: info.Size()})
		return nil
	})
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, err
}

func pluginError(w http.ResponseWriter, err error) {
	log.Printf("plugin management: %v", err)
	writeError(w, http.StatusInternalServerError, "plugin operation failed")
}

func (p *panel) pluginWorkspaceList(w http.ResponseWriter, r *http.Request) {
	root, err := openPluginRoot(p.modsDir)
	if err != nil {
		pluginError(w, err)
		return
	}
	defer root.Close()
	entries, err := p.pluginWorkspaceEntries(root)
	if err != nil {
		pluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Files []pluginWorkspaceEntry `json:"files"`
	}{entries})
}

func (p *panel) pluginWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("path")
	if !validWorkspacePath(name) {
		writeError(w, http.StatusBadRequest, "invalid workspace path")
		return
	}
	root, err := openPluginRoot(p.modsDir)
	if err != nil {
		pluginError(w, err)
		return
	}
	defer root.Close()
	name = pluginWorkspace + "/" + name
	if err := checkPluginPath(root, name, false); errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "file not found")
		return
	} else if err != nil {
		pluginError(w, err)
		return
	}
	f, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "file not found")
		return
	} else if err != nil {
		pluginError(w, err)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPluginFile+1))
	if err != nil || len(data) > maxPluginFile {
		writeError(w, http.StatusBadRequest, "file too large")
		return
	}
	writeJSON(w, http.StatusOK, pluginUploadFile{Path: strings.TrimPrefix(name, pluginWorkspace+"/"), Content: data})
}

func decodePluginFiles(w http.ResponseWriter, r *http.Request) ([]pluginUploadFile, bool) {
	var body struct {
		Files []pluginUploadFile `json:"files"`
	}
	if !decodeBody(w, r, &body) {
		return nil, false
	}
	if len(body.Files) == 0 || len(body.Files) > maxPluginFiles {
		writeError(w, http.StatusBadRequest, "expected 1 to 256 files")
		return nil, false
	}
	seen := make(map[string]bool)
	for _, file := range body.Files {
		if seen[file.Path] || len(file.Content) > maxPluginFile {
			writeError(w, http.StatusBadRequest, "duplicate path or file too large")
			return nil, false
		}
		seen[file.Path] = true
	}
	return body.Files, true
}

func (p *panel) pluginWorkspaceUpload(w http.ResponseWriter, r *http.Request) {
	files, ok := decodePluginFiles(w, r)
	if !ok {
		return
	}
	for _, f := range files {
		if !validWorkspacePath(f.Path) {
			writeError(w, http.StatusBadRequest, "invalid workspace path")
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
	for _, f := range files {
		if err := checkPluginPath(root, pluginWorkspace+"/"+f.Path, true); err != nil {
			pluginError(w, err)
			return
		}
	}
	for _, f := range files {
		if err := atomicPluginWrite(root, pluginWorkspace+"/"+f.Path, f.Content); err != nil {
			pluginError(w, err)
			return
		}
	}
	entries, err := p.pluginWorkspaceEntries(root)
	if err != nil {
		pluginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Files []pluginWorkspaceEntry `json:"files"`
	}{entries})
}

func packageModPath(name string) (string, bool) {
	if !validPluginPath(name) {
		return "", false
	}
	if strings.HasPrefix(name, "cfg/sourcemod/") {
		return name, true
	}
	const prefix = "addons/sourcemod/"
	if !strings.HasPrefix(name, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(name, prefix)
	if strings.HasPrefix(rel, "plugins/") {
		plugin := strings.TrimPrefix(rel, "plugins/")
		if !validModName(plugin, ".smx") || strings.EqualFold(plugin, "l4d2_panel_bridge.smx") {
			return "", false
		}
		return "sourcemod/plugins/" + plugin, true
	}
	for _, dir := range []string{"configs/", "gamedata/", "translations/", "extensions/"} {
		if strings.HasPrefix(rel, dir) && len(rel) > len(dir) {
			return "sourcemod/" + rel, true
		}
	}
	return "", false
}

// pluginDestination preserves the enabled/disabled state and refuses collisions
// with bundled plugins or ambiguous duplicate managed files.
func (p *panel) pluginDestination(root *os.Root, name string) (string, error) {
	active := "sourcemod/plugins/" + name
	disabled := "sourcemod/plugins/disabled/" + name
	for _, v := range []string{active, disabled} {
		if err := checkPluginPath(root, v, true); err != nil {
			return "", err
		}
	}
	_, a := root.Lstat(active)
	_, d := root.Lstat(disabled)
	if a != nil && !errors.Is(a, fs.ErrNotExist) {
		return "", a
	}
	if d != nil && !errors.Is(d, fs.ErrNotExist) {
		return "", d
	}
	if a == nil && d == nil {
		return "", errModConflict
	}
	if d == nil {
		return disabled, nil
	}
	if a == nil {
		return active, nil
	}
	for _, gamePath := range []string{filepath.Join(p.gameDir, "addons/sourcemod/plugins", name), filepath.Join(p.gameDir, "addons/sourcemod/plugins/disabled", name)} {
		info, err := os.Lstat(gamePath)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(gamePath)
			if err != nil {
				return "", err
			}
			if target == filepath.Join(p.modsDir, filepath.FromSlash(active)) {
				continue
			}
		}
		return "", errModConflict
	}
	return active, nil
}

func (p *panel) pluginPackageInstall(w http.ResponseWriter, r *http.Request) {
	files, ok := decodePluginFiles(w, r)
	if !ok {
		return
	}
	for _, f := range files {
		if _, ok := packageModPath(f.Path); !ok {
			writeError(w, http.StatusBadRequest, "invalid package path")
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
	dests := make([]string, len(files))
	installed := make([]string, len(files))
	for i, f := range files {
		dest, _ := packageModPath(f.Path)
		if strings.HasPrefix(dest, "sourcemod/plugins/") {
			dest, err = p.pluginDestination(root, path.Base(dest))
			if errors.Is(err, errModConflict) {
				writeError(w, http.StatusConflict, "plugin conflicts with an existing plugin")
				return
			}
			if err != nil {
				pluginError(w, err)
				return
			}
		}
		if err := checkPluginPath(root, dest, true); err != nil {
			pluginError(w, err)
			return
		}
		dests[i] = dest
		installed[i] = f.Path
	}
	for i, f := range files {
		if err := atomicPluginWrite(root, dests[i], f.Content); err != nil {
			pluginError(w, err)
			return
		}
		if !p.pending {
			p.pending = true
			if p.game != nil {
				p.game.broadcastMods()
			}
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Installed []string `json:"installed"`
	}{installed})
}

func (p *panel) pluginRemove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if !validModName(body.Name, ".smx") || strings.EqualFold(body.Name, "l4d2_panel_bridge.smx") {
		writeError(w, http.StatusBadRequest, "invalid plugin name")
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
	active := "sourcemod/plugins/" + body.Name
	disabled := "sourcemod/plugins/disabled/" + body.Name
	for _, name := range []string{active, disabled} {
		if err := checkPluginPath(root, name, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
			pluginError(w, err)
			return
		}
	}
	_, a := root.Lstat(active)
	_, d := root.Lstat(disabled)
	if a == nil && d == nil {
		writeError(w, http.StatusConflict, "duplicate managed plugin")
		return
	}
	name := active
	if a != nil {
		name = disabled
	}
	if err := root.Remove(name); errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "managed plugin not found")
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

func (p *panel) pluginCompile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source string `json:"source"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if !validWorkspacePath(body.Source) || !strings.HasSuffix(body.Source, ".sp") {
		writeError(w, http.StatusBadRequest, "invalid source path")
		return
	}
	name := strings.TrimSuffix(path.Base(body.Source), ".sp") + ".smx"
	if !validModName(name, ".smx") || strings.EqualFold(name, "l4d2_panel_bridge.smx") {
		writeError(w, http.StatusBadRequest, "invalid plugin name")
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
	source := pluginWorkspace + "/" + body.Source
	if err := checkPluginPath(root, source, false); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeError(w, http.StatusNotFound, "source not found")
		} else {
			pluginError(w, err)
		}
		return
	}
	info, err := root.Lstat(source)
	if errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusNotFound, "source not found")
		return
	} else if err != nil {
		pluginError(w, err)
		return
	} else if info.Size() > maxPluginFile {
		writeError(w, http.StatusBadRequest, "source too large")
		return
	}
	dest, err := p.pluginDestination(root, name)
	if errors.Is(err, errModConflict) {
		writeError(w, http.StatusConflict, "plugin conflicts with an existing plugin")
		return
	} else if err != nil {
		pluginError(w, err)
		return
	}
	compilerDir := filepath.Join(p.gameDir, "addons/sourcemod/scripting")
	compiler := filepath.Join(compilerDir, "spcomp64")
	if _, err := os.Stat(compiler); errors.Is(err, fs.ErrNotExist) {
		compiler = filepath.Join(compilerDir, "spcomp")
	}
	compilerInfo, err := os.Stat(compiler)
	if err != nil || !compilerInfo.Mode().IsRegular() || compilerInfo.Mode().Perm()&0111 == 0 {
		writeError(w, http.StatusServiceUnavailable, "SourcePawn compiler unavailable")
		return
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		pluginError(w, err)
		return
	}
	output := path.Join(path.Dir(dest), ".panel-build-"+hex.EncodeToString(random[:])+".smx")
	f, err := root.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		pluginError(w, err)
		return
	}
	f.Close()
	defer root.Remove(output)
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(75 * time.Second))
	includeDirs := []string{path.Dir(source), path.Join(pluginWorkspace, "include"), pluginWorkspace}
	args := make([]string, 0, 12)
	seenDirs := make(map[string]bool)
	for _, dir := range includeDirs {
		if seenDirs[dir] {
			continue
		}
		seenDirs[dir] = true
		if err := checkPluginPath(root, dir+"/probe.inc", false); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			pluginError(w, err)
			return
		}
		args = append(args, "-i", filepath.Join(p.modsDir, filepath.FromSlash(dir)))
	}
	args = append(args, "-i", filepath.Join(compilerDir, "include"), "-o", filepath.Join(p.modsDir, filepath.FromSlash(output)), filepath.Join(p.modsDir, filepath.FromSlash(source)))
	cmd := exec.CommandContext(ctx, compiler, args...)
	var diagnostics limitedPluginOutput
	cmd.Stdout = &diagnostics
	cmd.Stderr = &diagnostics
	err = cmd.Run()
	if err != nil {
		message := "SourcePawn compilation failed"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			message = "SourcePawn compilation timed out"
		}
		if diagnostics.Len() == 0 {
			_, _ = diagnostics.Write([]byte(err.Error()))
		}
		writeJSON(w, http.StatusUnprocessableEntity, struct {
			Error       string `json:"error"`
			Diagnostics string `json:"diagnostics"`
		}{message, diagnostics.String()})
		return
	}
	f, err = root.Open(output)
	if err != nil {
		pluginError(w, err)
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPluginFile+1))
	f.Close()
	if err != nil || len(data) == 0 || len(data) > maxPluginFile {
		pluginError(w, fmt.Errorf("compiler produced invalid output"))
		return
	}
	if err := atomicPluginWrite(root, dest, data); err != nil {
		pluginError(w, err)
		return
	}
	p.pending = true
	if p.game != nil {
		p.game.broadcastMods()
	}
	writeJSON(w, http.StatusOK, struct {
		Plugin      string `json:"plugin"`
		Diagnostics string `json:"diagnostics"`
	}{name, diagnostics.String()})
}

type limitedPluginOutput struct{ bytes.Buffer }

func (b *limitedPluginOutput) Write(p []byte) (int, error) {
	n := len(p)
	if b.Len() < 64<<10 {
		remaining := (64 << 10) - b.Len()
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.Buffer.Write(p)
	}
	return n, nil
}
