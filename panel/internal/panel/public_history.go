package panel

import (
	"database/sql"
	_ "embed"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const historyPageSize = 20

//go:embed templates/history.html
var historyHTML string

var historyTemplate = template.Must(template.New("history").Funcs(template.FuncMap{
	"utc": func(timestamp int64) string { return time.Unix(timestamp, 0).UTC().Format("2006-01-02 15:04 UTC") },
}).Parse(historyHTML))

type historyPageData struct {
	Sessions []gameSession
	Session  *gameSession
	Players  []rankedPlayer
	Page     int
	Previous int
	Next     int
}

func (p *panel) publicRoutes(w http.ResponseWriter, r *http.Request, settings publicSettings) {
	if p.publicCard(w, r, settings) {
		return
	}
	if r.URL.Path == "/" {
		p.publicLeaderboard(w, r)
		return
	}
	if r.URL.Path != "/history" && !strings.HasPrefix(r.URL.Path, "/history/") {
		http.NotFound(w, r)
		return
	}
	var id int64
	if r.URL.Path != "/history" {
		raw := strings.TrimPrefix(r.URL.Path, "/history/")
		var err error
		id, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
			http.NotFound(w, r)
			return
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodError(w, "GET, HEAD")
		return
	}
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 || page > int(^uint(0)>>1)/historyPageSize {
			http.Error(w, "Invalid page", http.StatusBadRequest)
			return
		}
	}
	data := historyPageData{Page: page}
	if r.URL.Path == "/history" {
		sessions, err := p.stats.gameSessions(r.Context(), historyPageSize+1, (page-1)*historyPageSize)
		if err != nil {
			http.Error(w, "Game history temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		if page > 1 && len(sessions) == 0 {
			http.NotFound(w, r)
			return
		}
		if len(sessions) > historyPageSize {
			data.Next = page + 1
			sessions = sessions[:historyPageSize]
		}
		if page > 1 {
			data.Previous = page - 1
		}
		data.Sessions = sessions
	} else {
		session, players, err := p.stats.gameSessionDetails(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Game history temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		data.Session, data.Players = &session, players
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	if r.Method == http.MethodGet {
		_ = historyTemplate.Execute(w, data)
	}
}
