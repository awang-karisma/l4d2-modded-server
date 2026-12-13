package panel

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"l4d2panel/internal/mapfile"
)

//go:embed web/dist/*
var web embed.FS

type panel struct {
	game             *supervisor
	stats            *statsStore
	gameDir, modsDir string
	operation        chan struct{}
	ctx              context.Context
	pending          bool // Guarded by operation.
	workshop         workshopService
	titles           workshopTitles
}

func (p *panel) acquire(ctx context.Context) bool {
	select {
	case p.operation <- struct{}{}:
		if ctx.Err() == nil {
			return true
		}
		p.release()
	case <-ctx.Done():
	}
	return false
}

func (p *panel) release() { <-p.operation }

func (p *panel) start() error {
	if err := p.game.start(); err != nil {
		return err
	}
	p.pending = false
	if p.game != nil {
		p.game.broadcastMods()
	}
	return nil
}

func (p *panel) handler(auth *panelAuth) http.Handler {
	if auth == nil {
		panic("panel auth is required")
	}
	assets, err := fs.Sub(web, "web/dist")
	if err != nil {
		panic(err)
	}
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("/api/status", readOnly(func(w http.ResponseWriter, _ *http.Request) {
		status, _ := p.game.status()
		writeJSON(w, http.StatusOK, status)
	}))
	apiMux.HandleFunc("/api/events", readOnly(p.eventsStream))
	apiMux.HandleFunc("/api/console", p.mutation(p.consoleAction))
	apiMux.HandleFunc("/api/logs", readOnly(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, struct {
			Lines []string `json:"lines"`
		}{p.game.logs.snapshot()})
	}))
	apiMux.HandleFunc("/api/rankings", readOnly(p.rankings))
	apiMux.HandleFunc("/api/campaigns", readOnly(p.campaigns))
	apiMux.HandleFunc("/api/server", p.mutation(p.serverAction))
	apiMux.HandleFunc("/api/server/stats", readOnly(p.serverStats))
	apiMux.HandleFunc("/api/maps", p.readWrite(p.maps, p.mapAction))
	apiMux.HandleFunc("/api/mods", p.readWrite(p.mods, p.modAction))
	apiMux.HandleFunc("/api/workshop", p.readWrite(p.workshopStatus, p.workshopStart))
	apiMux.HandleFunc("/api/workshop/events", readOnly(p.workshopEvents))
	apiMux.HandleFunc("/api/config", p.readWriteLimit(32<<10, p.gameConfigGet, p.gameConfigSave))
	apiMux.HandleFunc("/api/config/preview", p.mutationWithLimit(32<<10, p.gameConfigPreview))
	apiMux.HandleFunc("/api/setup", p.readWriteLimit(32<<10, p.setupGet, p.setupSave))
	apiMux.HandleFunc("/api/plugin-build/workspace", p.readWriteLimit(32<<20, p.pluginWorkspaceList, p.pluginWorkspaceUpload))
	apiMux.HandleFunc("/api/plugin-build/file", readOnly(p.pluginWorkspaceFile))
	apiMux.HandleFunc("/api/plugin-build/compile", p.mutation(p.pluginCompile))
	apiMux.HandleFunc("/api/plugin-build/install", p.mutationWithLimit(32<<20, p.pluginPackageInstall))
	apiMux.HandleFunc("/api/plugin-build/remove", p.mutation(p.pluginRemove))
	apiMux.HandleFunc("/api/native-addons", p.readWriteLimit(32<<20, p.nativeAddonList, p.nativeAddonInstall))
	apiMux.HandleFunc("/api/native-addons/remove", p.mutation(p.nativeAddonRemove))
	apiMux.HandleFunc("/api/public-settings", p.readWrite(p.publicSettingsGet, p.publicSettingsSave))
	apiMux.HandleFunc("/api/config/push", p.mutation(p.configAction(false)))
	apiMux.HandleFunc("/api/config/pull", p.mutation(p.configAction(true)))
	apiMux.HandleFunc("/api/commands", readOnly(p.commandsList))
	apiMux.HandleFunc("/api/commands/refresh", p.mutation(p.commandsRefresh))
	apiMux.HandleFunc("/api/commands/execute", p.mutation(p.commandsExecute))
	apiMux.HandleFunc("/api/players", readOnly(p.playersList))
	apiMux.HandleFunc("/api/admins", p.readWrite(p.adminsStatus, p.adminsMutate))
	apiMux.HandleFunc("/api/plugin-configs", readOnly(p.pluginConfigsList))
	apiMux.HandleFunc("/api/plugin-configs/file", p.readWriteLimit(1<<20, p.pluginConfigRead, p.pluginConfigSave))
	apiMux.HandleFunc("/api/plugin-configs/reset", p.mutation(p.pluginConfigReset))
	apiMux.HandleFunc("/api/plugin-configs/reload", p.mutation(p.pluginConfigReload))
	apiMux.HandleFunc("/api", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "API endpoint not found")
	})
	apiMux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "API endpoint not found")
	})
	files := http.FileServerFS(assets)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		settings, err := p.loadPublicSettings()
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "public settings unavailable")
			return
		}
		if settings.Enabled {
			if equalAuthority(r.Host, settings.PublicHost) || (settings.MOTDHTTPHost != "" && equalAuthority(r.Host, settings.MOTDHTTPHost)) {
				p.publicRoutes(w, r, settings)
				return
			}
			if !equalAuthority(r.Host, settings.PanelHost) {
				http.NotFound(w, r)
				return
			}
		}
		if auth.oidc != nil && !equalAuthority(r.Host, auth.oidc.originAuthority) {
			http.NotFound(w, r)
			return
		}
		if r.URL.RawPath != "" || strings.Contains(r.URL.Path, "\\") || (r.URL.Path != "/api/" && r.URL.Path != path.Clean(r.URL.Path)) {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/auth" || strings.HasPrefix(r.URL.Path, "/auth/") {
			if auth.oidc == nil {
				http.NotFound(w, r)
				return
			}
			switch r.URL.Path {
			case "/auth/login":
				if r.Method != http.MethodGet {
					methodError(w, "GET")
					return
				}
				auth.oidc.handleLogin(w, r)
			case "/auth/callback":
				if r.Method != http.MethodGet {
					methodError(w, "GET")
					return
				}
				auth.oidc.handleCallback(w, r)
			case "/auth/logout":
				if r.Method != http.MethodPost {
					methodError(w, "POST")
					return
				}
				auth.oidc.handleLogout(w, r)
			default:
				http.NotFound(w, r)
			}
			return
		}

		isAPI := r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/")
		if auth.oidc != nil {
			if r.URL.Path == "/api/auth" {
				if r.Method != http.MethodGet {
					methodError(w, "GET")
					return
				}
				_, authenticated := auth.oidc.lookupSession(r)
				writeJSON(w, http.StatusOK, authStatusResponse{Mode: "oidc", Authenticated: authenticated})
				return
			}
			if isAPI {
				sess, ok := auth.oidc.lookupSession(r)
				if !ok {
					writeError(w, http.StatusUnauthorized, "sign in as admin")
					return
				}
				ctx, cleanup := auth.oidc.sessionContext(r.Context(), sess)
				defer cleanup()
				apiMux.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				methodError(w, "GET, HEAD")
				return
			}
			files.ServeHTTP(w, r)
			return
		}

		user, supplied, ok := r.BasicAuth()
		hash := sha256.Sum256([]byte(supplied))
		if !ok || subtle.ConstantTimeCompare(hash[:], auth.basicDigest[:]) != 1 || user != "admin" {
			w.Header().Set("WWW-Authenticate", `Basic realm="L4D2 panel", charset="UTF-8"`)
			writeError(w, http.StatusUnauthorized, "sign in as admin")
			return
		}
		if r.URL.Path == "/api/auth" {
			if r.Method != http.MethodGet {
				methodError(w, "GET")
				return
			}
			writeJSON(w, http.StatusOK, authStatusResponse{Mode: "basic", Authenticated: true})
			return
		}
		if isAPI {
			apiMux.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodError(w, "GET, HEAD")
			return
		}
		files.ServeHTTP(w, r)
	})
}

func loopbackHost(authority string) bool {
	host := authority
	if h, port, err := net.SplitHostPort(authority); err == nil {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
		host = h
	} else if authority == "[::1]" {
		host = "::1"
	}
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

func sameOrigin(r *http.Request) bool {
	for _, site := range r.Header.Values("Sec-Fetch-Site") {
		if site != "same-origin" {
			return false
		}
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true // Non-browser clients must still send application/json.
	}
	if len(origins) != 1 {
		return false
	}
	origin, err := url.Parse(origins[0])
	if err != nil || origin.Host == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return false
	}
	scheme, defaultPort := "http", "80"
	if r.TLS != nil {
		scheme, defaultPort = "https", "443"
	}
	if origin.Scheme != scheme {
		// A TLS-terminating proxy leaves r.TLS nil. Browser-controlled Fetch
		// Metadata, unlike forwarded headers, establishes the public origin.
		if r.TLS != nil || origin.Scheme != "https" || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			return false
		}
		defaultPort = "443"
	}
	request := url.URL{Host: r.Host}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		return defaultPort
	}
	return strings.EqualFold(origin.Hostname(), request.Hostname()) && port(origin) == port(&request)
}

func readOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			methodError(w, "GET")
			return
		}
		next(w, r)
	}
}

func (p *panel) readWrite(read, write http.HandlerFunc) http.HandlerFunc {
	return p.readWriteLimit(4096, read, write)
}

func (p *panel) readWriteLimit(limit int64, read, write http.HandlerFunc) http.HandlerFunc {
	mutation := p.mutationWithLimit(limit, write)
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			read(w, r)
		case http.MethodPost:
			mutation(w, r)
		default:
			methodError(w, "GET, POST")
		}
	}
}

func (p *panel) mutation(next http.HandlerFunc) http.HandlerFunc {
	return p.mutationWithLimit(4096, next)
}

func (p *panel) mutationWithLimit(limit int64, next http.HandlerFunc) http.HandlerFunc {
	return p.mutationWithMethod(http.MethodPost, limit, next)
}

func (p *panel) mutationWithMethod(method string, limit int64, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			methodError(w, method)
			return
		}
		if !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "cross-origin requests are not allowed")
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next(w, r)
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid JSON request")
		return false
	}
	return true
}

func methodError(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, struct {
		Error string `json:"error"`
	}{message})
}

func (p *panel) serverAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Action != "start" && body.Action != "stop" && body.Action != "restart" {
		writeError(w, http.StatusBadRequest, "action must be start, stop, or restart")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	if body.Action == "start" || body.Action == "restart" {
		complete, checkErr := gameSetupComplete(r.Context(), p.stats.db)
		if checkErr != nil {
			writeError(w, http.StatusInternalServerError, "could not check game setup")
			return
		}
		if !complete {
			writeError(w, http.StatusConflict, errSetupRequired.Error())
			return
		}
	}
	var err error
	switch body.Action {
	case "start":
		err = p.start()
	case "stop":
		err = p.game.stop(false)
	case "restart":
		err = p.game.stop(true)
		if err == nil && p.ctx.Err() == nil {
			err = p.start()
		} else if err == nil {
			err = p.game.stop(false)
		}
	}
	if errors.Is(err, errRunning) || errors.Is(err, errSetupRequired) {
		writeError(w, http.StatusConflict, err.Error())
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (p *panel) maps(w http.ResponseWriter, r *http.Request) {
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	maps, err := listMaps(p.gameDir)
	if err != nil {
		log.Printf("map scan: %v", err)
		writeError(w, http.StatusInternalServerError, "could not read the map catalog")
		return
	}
	p.addWorkshopTitles(maps)
	writeJSON(w, http.StatusOK, struct {
		Maps []mapItem `json:"maps"`
	}{maps})
}

func (p *panel) mapAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if !mapfile.ValidName(body.Name) {
		writeError(w, http.StatusBadRequest, "invalid map name")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	maps, err := listMaps(p.gameDir)
	if err != nil {
		log.Printf("map scan: %v", err)
		writeError(w, http.StatusInternalServerError, "could not read the map catalog")
		return
	}
	for _, item := range maps {
		if item.Name == body.Name {
			err := p.game.changeMap(item.Name)
			if errors.Is(err, errNotRunning) {
				writeError(w, http.StatusConflict, err.Error())
			} else if err != nil {
				writeError(w, http.StatusServiceUnavailable, "could not send changelevel to the game process")
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
	}
	writeError(w, http.StatusNotFound, "map is not in the catalog")
}

func (p *panel) mods(w http.ResponseWriter, r *http.Request) {
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	mods, err := listMods(p.gameDir, p.modsDir, modSpecs[:])
	if err != nil {
		log.Printf("mod scan: %v", err)
		writeError(w, http.StatusInternalServerError, "could not read installed mods")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Mods    []modItem `json:"mods"`
		Pending bool      `json:"pending_restart"`
	}{mods, p.pending})
}

func (p *panel) modAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Enabled == nil {
		writeError(w, http.StatusBadRequest, "enabled must be true or false")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	changed, err := toggleMod(p.modsDir, body.Kind, body.Name, *body.Enabled)
	switch {
	case errors.Is(err, errInvalidMod):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, errUnknownMod):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errModConflict):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		log.Printf("mod rename: %v", err)
		writeError(w, http.StatusInternalServerError, "could not move the managed mod")
	default:
		if changed {
			p.pending = true
			if p.game != nil {
				p.game.broadcastMods()
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (p *panel) campaigns(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	campaigns, err := p.stats.campaigns(ctx)
	if err != nil {
		log.Printf("campaigns query: %v", err)
		writeError(w, http.StatusServiceUnavailable, "rankings database is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Campaigns []campaignInfo `json:"campaigns"`
	}{campaigns})
}

func (p *panel) rankings(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	q := r.URL.Query()
	var campaignID int64
	if raw := strings.TrimSpace(q.Get("campaign")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "invalid campaign id")
			return
		}
		campaignID = parsed
	}
	mapName := strings.TrimSpace(q.Get("map"))
	players, err := p.stats.filteredRankings(ctx, campaignID, mapName)
	if err != nil {
		log.Printf("rankings query: %v", err)
		writeError(w, http.StatusServiceUnavailable, "rankings database is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Players []rankedPlayer `json:"players"`
		Dropped uint64         `json:"dropped_events"`
	}{players, p.stats.dropped.Load()})
}

var (
	eventsKeepalive    = 15 * time.Second
	eventsWriteTimeout = 5 * time.Second
)

func (p *panel) eventsStream(w http.ResponseWriter, r *http.Request) {
	controller := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")

	writeRaw := func(msg string) bool {
		if err := controller.SetWriteDeadline(time.Now().Add(eventsWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := io.WriteString(w, msg); err != nil {
			return false
		}
		if err := controller.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if err := controller.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		return true
	}

	writeEvent := func(name string, data []byte) bool {
		if err := controller.SetWriteDeadline(time.Now().Add(eventsWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data); err != nil {
			return false
		}
		if err := controller.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if err := controller.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		return true
	}

	ch, unsubscribe := p.game.subscribe()
	defer unsubscribe()

	status, _ := p.game.status()
	statusJSON, err := json.Marshal(status)
	if err != nil || !writeEvent("status", statusJSON) {
		return
	}

	logsJSON, err := json.Marshal(struct {
		Lines []string `json:"lines"`
	}{Lines: p.game.logs.snapshot()})
	if err != nil || !writeEvent("logs", logsJSON) {
		return
	}

	ticker := time.NewTicker(eventsKeepalive)
	defer ticker.Stop()

	var appDone <-chan struct{}
	if p.ctx != nil {
		appDone = p.ctx.Done()
	}

	for {
		select {
		case <-appDone:
			return
		case <-r.Context().Done():
			return
		case ev := <-ch:
			if !writeEvent(ev.name, ev.data) {
				return
			}
		case <-ticker.C:
			if !writeRaw(": keepalive\n\n") {
				return
			}
		}
	}
}

func (p *panel) consoleAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Command string `json:"command"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if len(body.Command) == 0 || len(body.Command) > 512 || strings.ContainsAny(body.Command, "\r\n\x00") {
		writeError(w, http.StatusBadRequest, "invalid console command")
		return
	}
	if err := p.game.consoleCommand(body.Command); errors.Is(err, errNotRunning) || errors.Is(err, errCommandBusy) {
		writeError(w, http.StatusConflict, err.Error())
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (p *panel) commandsList(w http.ResponseWriter, r *http.Request) {
	available, cmds, err := p.game.getCommands(false)
	if err != nil {
		available = false
		cmds = []CommandInfo{}
	}
	if cmds == nil {
		cmds = []CommandInfo{}
	}
	writeJSON(w, http.StatusOK, struct {
		Available bool          `json:"available"`
		Commands  []CommandInfo `json:"commands"`
	}{
		Available: available,
		Commands:  cmds,
	})
}

func (p *panel) commandsRefresh(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if r.ContentLength != 0 {
		if !decodeBody(w, r, &body) {
			return
		}
	}
	available, cmds, err := p.game.getCommands(true)
	if err != nil {
		available = false
		cmds = []CommandInfo{}
	}
	if cmds == nil {
		cmds = []CommandInfo{}
	}
	writeJSON(w, http.StatusOK, struct {
		Available bool          `json:"available"`
		Commands  []CommandInfo `json:"commands"`
	}{
		Available: available,
		Commands:  cmds,
	})
}

func (p *panel) playersList(w http.ResponseWriter, r *http.Request) {
	players, err := p.game.getPlayers()
	if err != nil || players == nil {
		players = []PlayerInfo{}
	}
	writeJSON(w, http.StatusOK, struct {
		Players []PlayerInfo `json:"players"`
	}{
		Players: players,
	})
}

func (p *panel) commandsExecute(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Command     string `json:"command"`
		Args        string `json:"args"`
		FullCommand string `json:"full_command"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if strings.ContainsAny(body.Command, "\r\n\x00") || strings.ContainsAny(body.Args, "\r\n\x00") || strings.ContainsAny(body.FullCommand, "\r\n\x00") {
		writeError(w, http.StatusBadRequest, "invalid command characters")
		return
	}
	var toExec string
	if body.FullCommand != "" {
		toExec = strings.TrimSpace(body.FullCommand)
	} else if body.Command != "" {
		cmd := strings.TrimSpace(body.Command)
		args := strings.TrimSpace(body.Args)
		if args != "" {
			toExec = cmd + " " + args
		} else {
			toExec = cmd
		}
	} else {
		writeError(w, http.StatusBadRequest, "command or full_command required")
		return
	}

	if len(toExec) == 0 || len(toExec) > 512 {
		writeError(w, http.StatusBadRequest, "invalid command length")
		return
	}

	if err := p.game.executeWithFeedback(toExec, 5*time.Second, 1500*time.Millisecond); errors.Is(err, errNotRunning) || errors.Is(err, errCommandBusy) {
		writeError(w, http.StatusConflict, err.Error())
	} else if errors.Is(err, errCommandEchoTimeout) {
		writeError(w, http.StatusGatewayTimeout, err.Error())
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}
