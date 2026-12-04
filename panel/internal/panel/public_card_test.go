package panel

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicPlayerCards(t *testing.T) {
	stats, err := openStats(filepath.Join(t.TempDir(), "cards.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()
	const steam = "76561197960265729"
	const other = "76561197960265730"
	if _, err := stats.db.Exec(`INSERT INTO players(steam_id,name,points,common_kills,special_kills,headshots,revives,campaigns) VALUES (?, 'Current', 1, 2, 3, 4, 5, 0), (?, 'Seen', 0, 0, 0, 0, 0, 0)`, steam, other); err != nil {
		t.Fatal(err)
	}
	if _, err := stats.db.Exec(`INSERT INTO game_sessions(id,map_name,started_at) VALUES (1,'first_map',100), (2,'second_map',200)`); err != nil {
		t.Fatal(err)
	}
	if _, err := stats.db.Exec(`INSERT INTO player_sessions(game_session_id,steam_id,name,map_name,started_at,ended_at,points,common_kills,special_kills,headshots,revives) VALUES
		(1,?, 'Recorded', 'first_map', 101, 102, 11, 12, 13, 14, 15), (2,?, 'Other run', 'second_map', 201, 202, 21, 22, 23, 24, 25)`, steam, other); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	lifetime, err := stats.playerCard(ctx, steam, 0)
	if err != nil || lifetime.Name != "Current" || lifetime.Points != 1 || lifetime.MapName != "" {
		t.Fatalf("lifetime: %+v, %v", lifetime, err)
	}
	game, err := stats.playerCard(ctx, steam, 1)
	if err != nil || game.Name != "Recorded" || game.MapName != "first_map" || game.StartedAt != 100 || game.Points != 11 || game.Common != 12 || game.Special != 13 || game.Headshots != 14 || game.Revives != 15 {
		t.Fatalf("game: %+v, %v", game, err)
	}
	if _, err := stats.playerCard(ctx, steam, 2); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("wrong pair: %v", err)
	}
	if seen, err := stats.playerCard(ctx, other, 0); err != nil || seen.Name != "Seen" {
		t.Fatalf("seen-only player: %+v, %v", seen, err)
	}
	if _, err := stats.db.Exec(`UPDATE players SET name='' WHERE steam_id=?`, other); err != nil {
		t.Fatal(err)
	}
	if seen, err := stats.playerCard(ctx, other, 0); err != nil || seen.Name != other {
		t.Fatalf("blank name fallback: %+v, %v", seen, err)
	}

	p := &panel{stats: stats, game: &supervisor{state: "stopped"}, ctx: ctx}
	h := p.handler(newBasicAuth("secret"))
	settings, _ := json.Marshal(publicSettings{Enabled: true, PanelHost: "panel.example", PublicHost: "scores.example", Scheme: "https", MOTDHTTPHost: "motd.example"})
	setup := httptest.NewRequest(http.MethodPost, "http://panel.example/api/public-settings", bytes.NewReader(settings))
	setup.Header.Set("Content-Type", "application/json")
	setup.SetBasicAuth("admin", "secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, setup)
	if w.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", w.Code, w.Body.String())
	}
	request := func(host, path, method, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+host+path, nil)
		r.Header.Set("X-Forwarded-Host", "attacker.example")
		r.Header.Set("X-Forwarded-Proto", "http")
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	lifetimePath := "/players/" + steam + "/card.png"
	pagePath := "/players/" + steam + "/card"
	gamePath := "/history/1/players/" + steam + "/card.png"
	gamePagePath := "/history/1/players/" + steam + "/card"
	for _, host := range []string{"scores.example", "motd.example"} {
		page := request(host, pagePath, http.MethodGet, "")
		if page.Code != http.StatusOK || page.Header().Get("Content-Type") != "text/html; charset=utf-8" || page.Header().Get("Location") != "" || !strings.Contains(page.Header().Get("Content-Security-Policy"), "default-src 'none'") {
			t.Fatalf("card page %s: %d %v", host, page.Code, page.Header())
		}
		for _, markup := range []string{
			`<meta property="og:title" content="Current - Lifetime player card">`,
			`<meta property="og:type" content="website">`,
			`<meta property="og:url" content="https://scores.example` + pagePath + `">`,
			`<meta property="og:image" content="https://scores.example` + lifetimePath + `">`,
			`<meta property="og:image:width" content="1200">`,
			`<meta property="og:image:height" content="630">`,
			`<meta property="og:image:alt" content="Current - Lifetime player card">`,
			`<meta name="twitter:card" content="summary_large_image">`,
			`<meta http-equiv="refresh" content="0; url=` + lifetimePath + `">`,
			`<a href="` + lifetimePath + `">View player card</a>`,
		} {
			if !strings.Contains(page.Body.String(), markup) {
				t.Fatalf("card page %s missing %s: %s", host, markup, page.Body.String())
			}
		}
		if head := request(host, pagePath, http.MethodHead, ""); head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Type") != page.Header().Get("Content-Type") {
			t.Fatalf("HEAD card page: %d %v", head.Code, head.Header())
		}
		if post := request(host, pagePath, http.MethodPost, ""); post.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST card page: %d", post.Code)
		}
		gamePage := request(host, gamePagePath, http.MethodGet, "")
		if gamePage.Code != http.StatusOK || gamePage.Header().Get("Content-Type") != "text/html; charset=utf-8" || gamePage.Header().Get("Cache-Control") != "no-cache" || gamePage.Header().Get("Content-Security-Policy") != "default-src 'none'; base-uri 'none'; frame-ancestors 'none'" || gamePage.Header().Get("Location") != "" {
			t.Fatalf("game card page %s: %d %v", host, gamePage.Code, gamePage.Header())
		}
		for _, markup := range []string{
			`<meta property="og:title" content="Recorded - first_map game card">`,
			`<meta property="og:type" content="website">`,
			`<meta property="og:url" content="https://scores.example` + gamePagePath + `">`,
			`<meta property="og:image" content="https://scores.example` + gamePath + `">`,
			`<meta property="og:image:width" content="1200">`,
			`<meta property="og:image:height" content="630">`,
			`<meta property="og:image:alt" content="Recorded - first_map game card">`,
			`<meta name="twitter:card" content="summary_large_image">`,
			`<meta http-equiv="refresh" content="0; url=` + gamePath + `">`,
			`<a href="` + gamePath + `">View player card</a>`,
		} {
			if !strings.Contains(gamePage.Body.String(), markup) {
				t.Fatalf("game card page %s missing %s: %s", host, markup, gamePage.Body.String())
			}
		}
		if head := request(host, gamePagePath, http.MethodHead, ""); head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Type") != gamePage.Header().Get("Content-Type") {
			t.Fatalf("HEAD game card page: %d %v", head.Code, head.Header())
		}
		if post := request(host, gamePagePath, http.MethodPost, ""); post.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST game card page: %d", post.Code)
		}
		for _, path := range []string{lifetimePath, gamePath} {
			get := request(host, path, http.MethodGet, "")
			if get.Code != 200 || get.Header().Get("Content-Type") != "image/png" || get.Header().Get("Cache-Control") != "no-cache" || get.Header().Get("ETag") == "" {
				t.Fatalf("GET %s %s: %d %v", host, path, get.Code, get.Header())
			}
			if _, err := png.Decode(bytes.NewReader(get.Body.Bytes())); err != nil {
				t.Fatalf("invalid PNG: %v", err)
			}
			head := request(host, path, http.MethodHead, "")
			if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("ETag") != get.Header().Get("ETag") {
				t.Fatalf("HEAD %s: %d %v", path, head.Code, head.Header())
			}
			cached := request(host, path, http.MethodGet, "W/"+get.Header().Get("ETag"))
			if cached.Code != http.StatusNotModified || cached.Body.Len() != 0 || cached.Header().Get("Cache-Control") != "no-cache" {
				t.Fatalf("conditional %s: %d %v", path, cached.Code, cached.Header())
			}
			if post := request(host, path, http.MethodPost, ""); post.Code != http.StatusMethodNotAllowed {
				t.Fatalf("POST %s: %d", path, post.Code)
			}
		}
		for _, path := range []string{"/players/" + other + "0/card.png", "/players/76561197960265731/card.png", "/players/" + other + "0/card", "/players/76561197960265731/card", "/history/2/players/" + steam + "/card.png", "/history/99/players/" + steam + "/card.png", "/history/01/players/" + steam + "/card.png", "/history/2/players/" + steam + "/card", "/history/99/players/" + steam + "/card", "/history/01/players/" + steam + "/card", "/history/1/players/invalid/card", "/history/1/players/76561197960265731/card"} {
			notFound := request(host, path, http.MethodGet, "")
			if notFound.Code != 404 || notFound.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("missing %s: %d %v", path, notFound.Code, notFound.Header())
			}
		}
		if page := request(host, "/", http.MethodGet, "").Body.String(); !strings.Contains(page, `href="`+lifetimePath+`"`) || !strings.Contains(page, `>Lifetime card</a>`) {
			t.Fatalf("leaderboard card link missing: %s", page)
		}
		if page := request(host, "/history/1", http.MethodGet, "").Body.String(); !strings.Contains(page, `href="`+gamePath+`">Game card</a>`) {
			t.Fatalf("game card link missing: %s", page)
		}
	}
	if w := request("panel.example", lifetimePath, http.MethodGet, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("panel isolation: %d", w.Code)
	}
	if w := request("panel.example", pagePath, http.MethodGet, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("panel page isolation: %d", w.Code)
	}
	if w := request("panel.example", gamePagePath, http.MethodGet, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("panel game page isolation: %d", w.Code)
	}
	if _, err := stats.db.Exec(`UPDATE game_sessions SET map_name='' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if page := request("scores.example", gamePagePath, http.MethodGet, ""); page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `<meta property="og:title" content="Recorded - Game card">`) {
		t.Fatalf("empty map title: %d %s", page.Code, page.Body.String())
	}
	before := request("scores.example", lifetimePath, http.MethodGet, "").Header().Get("ETag")
	if _, err := stats.db.Exec(`UPDATE players SET points=99 WHERE steam_id=?`, steam); err != nil {
		t.Fatal(err)
	}
	updated, err := stats.playerCard(ctx, steam, 0)
	if err != nil || updated.Points != 99 {
		t.Fatalf("fresh lookup: %+v, %v", updated, err)
	}
	after := request("scores.example", lifetimePath, http.MethodGet, before)
	if after.Code != http.StatusOK || after.Header().Get("ETag") == before {
		t.Fatalf("stale card: %d %v", after.Code, after.Header())
	}
}
