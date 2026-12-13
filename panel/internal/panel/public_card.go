package panel

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"l4d2panel/internal/steamid"
)

var playerCardPage = template.Must(template.New("player-card").Parse(`<!doctype html>
<html><head>
<meta charset="utf-8">
<title>{{.Title}}</title>
<meta property="og:title" content="{{.Title}}">
<meta property="og:type" content="website">
<meta property="og:url" content="{{.URL}}">
<meta property="og:image" content="{{.ImageURL}}">
<meta property="og:image:width" content="1200">
<meta property="og:image:height" content="630">
<meta property="og:image:alt" content="{{.Title}}">
<meta name="twitter:card" content="summary_large_image">
<meta http-equiv="refresh" content="0; url={{.ImagePath}}">
</head><body><a href="{{.ImagePath}}">View player card</a></body></html>`))

// playerCard reads committed data directly, rather than the periodically refreshed rankings.
func (s *statsStore) playerCard(ctx context.Context, steamID string, gameID int64) (cardData, error) {
	var card cardData
	card.SteamID = steamID
	var row *sql.Row
	if gameID == 0 {
		row = s.db.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(name, ''), CAST(steam_id AS TEXT)), points, common_kills, special_kills, headshots, revives
			FROM players WHERE steam_id = ?`, steamID)
		err := row.Scan(&card.Name, &card.Points, &card.Common, &card.Special, &card.Headshots, &card.Revives)
		return card, err
	}
	row = s.db.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(ps.name, ''), CAST(ps.steam_id AS TEXT)), gs.map_name,
		gs.started_at, ps.points, ps.common_kills, ps.special_kills, ps.headshots, ps.revives
		FROM player_sessions ps JOIN game_sessions gs ON gs.id = ps.game_session_id
		WHERE gs.id = ? AND ps.steam_id = ?`, gameID, steamID)
	err := row.Scan(&card.Name, &card.MapName, &card.StartedAt, &card.Points, &card.Common, &card.Special, &card.Headshots, &card.Revives)
	return card, err
}

func (p *panel) publicCard(w http.ResponseWriter, r *http.Request, settings publicSettings) bool {
	parts := strings.Split(r.URL.Path, "/")
	var steamID string
	var gameID int64
	page := false
	if len(parts) == 4 && parts[1] == "players" && (parts[3] == "card.png" || parts[3] == "card") {
		steamID = parts[2]
		page = parts[3] == "card"
	} else if len(parts) == 6 && parts[1] == "history" && parts[3] == "players" && (parts[5] == "card.png" || parts[5] == "card") {
		var err error
		gameID, err = strconv.ParseInt(parts[2], 10, 64)
		if err != nil || gameID <= 0 || strconv.FormatInt(gameID, 10) != parts[2] {
			http.NotFound(w, r)
			return true
		}
		steamID = parts[4]
		page = parts[5] == "card"
	} else {
		return false
	}
	if _, ok := steamid.ParseSteam64(steamID); !ok {
		http.NotFound(w, r)
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodError(w, "GET, HEAD")
		return true
	}
	card, err := p.stats.playerCard(r.Context(), steamID, gameID)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return true
	}
	if err != nil {
		http.Error(w, "Player card temporarily unavailable", http.StatusServiceUnavailable)
		return true
	}
	if page {
		path := "/players/" + steamID + "/card"
		title := card.Name + " - Lifetime player card"
		if gameID > 0 {
			path = "/history/" + strconv.FormatInt(gameID, 10) + "/players/" + steamID + "/card"
			title = card.Name + " - Game card"
			if card.MapName != "" {
				title = card.Name + " - " + card.MapName + " game card"
			}
		}
		url := settings.Scheme + "://" + settings.PublicHost + path
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-cache")
		if r.Method == http.MethodGet {
			_ = playerCardPage.Execute(w, struct{ Title, URL, ImageURL, ImagePath string }{
				Title: title, URL: url, ImageURL: url + ".png", ImagePath: path + ".png",
			})
		}
		return true
	}
	png, etag, err := renderPlayerCard(card)
	if err != nil {
		http.Error(w, "Player card temporarily unavailable", http.StatusServiceUnavailable)
		return true
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", etag)
	http.ServeContent(w, r, "card.png", time.Time{}, bytes.NewReader(png))
	return true
}
