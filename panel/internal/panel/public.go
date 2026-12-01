package panel

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type publicSettings struct {
	Enabled      bool   `json:"enabled"`
	PanelHost    string `json:"panel_host"`
	PublicHost   string `json:"public_host"`
	Scheme       string `json:"scheme"`
	MOTDHTTPHost string `json:"motd_http_host"`
}

func (p *panel) loadPublicSettings() (publicSettings, error) {
	settings := publicSettings{Scheme: "http"}
	if p.stats == nil {
		return settings, nil
	}
	var data string
	err := p.stats.db.QueryRow(`SELECT settings FROM public_settings WHERE id=1`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal([]byte(data), &settings); err != nil {
		return settings, err
	}
	return settings, nil
}

// Authorities are exact: an explicitly configured port must also be present in Host.
func validAuthority(s string) bool {
	if s == "" || len(s) > 253 || strings.TrimSpace(s) != s || strings.ContainsAny(s, "/?#@\\%") {
		return false
	}
	u, err := url.Parse("http://" + s)
	if err != nil || u.Host != s || u.Hostname() == "" || u.User != nil {
		return false
	}
	if strings.Contains(s, ":") && net.ParseIP(u.Hostname()) == nil && strings.Count(s, ":") > 1 {
		return false
	}
	if strings.HasSuffix(s, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	host := u.Hostname()
	if net.ParseIP(host) != nil {
		return true
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func equalAuthority(a, b string) bool {
	return validAuthority(a) && validAuthority(b) && strings.EqualFold(a, b)
}

func (p *panel) publicSettingsGet(w http.ResponseWriter, r *http.Request) {
	s, err := p.loadPublicSettings()
	if err != nil {
		writeError(w, 500, "could not load public settings")
		return
	}
	writeJSON(w, 200, s)
}

func (p *panel) publicSettingsSave(password string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var s publicSettings
		if !decodeBody(w, r, &s) {
			return
		}
		if s.Scheme != "http" && s.Scheme != "https" {
			writeError(w, 400, "scheme must be http or https")
			return
		}
		if (s.PanelHost != "" && !validAuthority(s.PanelHost)) || (s.PublicHost != "" && !validAuthority(s.PublicHost)) || (s.MOTDHTTPHost != "" && !validAuthority(s.MOTDHTTPHost)) {
			writeError(w, 400, "invalid host authority")
			return
		}
		if s.Enabled && (!validAuthority(s.PanelHost) || !validAuthority(s.PublicHost) || equalAuthority(s.PanelHost, s.PublicHost)) {
			writeError(w, 400, "distinct panel and public hosts are required")
			return
		}
		if s.MOTDHTTPHost != "" && equalAuthority(s.PanelHost, s.MOTDHTTPHost) {
			writeError(w, 400, "MOTD HTTP host must differ from the panel host")
			return
		}
		if s.Enabled && !equalAuthority(r.Host, s.PanelHost) {
			writeError(w, 400, "open the panel using the configured panel host before enabling it")
			return
		}
		if s.Enabled && password == "" {
			writeError(w, 400, "a panel password is required to enable the public leaderboard")
			return
		}
		if p.stats == nil {
			writeError(w, 503, "public settings unavailable")
			return
		}
		data, err := json.Marshal(s)
		if err == nil {
			_, err = p.stats.db.Exec(`INSERT INTO public_settings(id,settings) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET settings=excluded.settings`, string(data))
		}
		if err != nil {
			writeError(w, 500, "could not save public settings")
			return
		}
		writeJSON(w, 200, s)
	}
}

func (s publicSettings) motdURL() string {
	if s.MOTDHTTPHost != "" {
		return "http://" + s.MOTDHTTPHost + "/"
	}
	return s.Scheme + "://" + s.PublicHost + "/"
}

// A dedicated file leaves the operator's motd.txt untouched. Selection changes at restart.
func (s *supervisor) publicMOTDArgs() ([]string, error) {
	if s.stats == nil {
		return nil, nil
	}
	p := panel{stats: s.stats}
	settings, err := p.loadPublicSettings()
	if err != nil || !settings.Enabled {
		return nil, err
	}
	path := filepath.Join(s.launch.gameDir, "l4d2-panel-motd.txt")
	if err := os.WriteFile(path, []byte(settings.motdURL()+"\n"), 0644); err != nil {
		return nil, fmt.Errorf("write public MOTD: %w", err)
	}
	return []string{"+motdfile", "l4d2-panel-motd.txt"}, nil
}

//go:embed templates/leaderboard.html
var leaderboardHTML string

type leaderboardData struct {
	Players    []rankedPlayer
	Campaigns  []campaignInfo
	CampaignID int64
	MapName    string
}

var leaderboardTemplate = template.Must(template.New("leaderboard").Parse(leaderboardHTML))

func (p *panel) publicLeaderboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodError(w, "GET, HEAD")
		return
	}
	q := r.URL.Query()
	var campaignID int64
	if raw := strings.TrimSpace(q.Get("campaign")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			campaignID = parsed
		}
	}
	mapName := strings.TrimSpace(q.Get("map"))
	players, err := p.stats.filteredRankings(r.Context(), campaignID, mapName)
	if err != nil {
		http.Error(w, "Leaderboard temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	campaigns, err := p.stats.campaigns(r.Context())
	if err != nil {
		http.Error(w, "Leaderboard temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The page is self-contained for older in-game browsers.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	if r.Method == http.MethodGet {
		_ = leaderboardTemplate.Execute(w, leaderboardData{
			Players:    players,
			Campaigns:  campaigns,
			CampaignID: campaignID,
			MapName:    mapName,
		})
	}
}
