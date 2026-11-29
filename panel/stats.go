package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

const (
	statsPrefix   = "[L4D2STATS/1]"
	statsPrefixV2 = "[L4D2STATS/2]"
	queueSize     = 2048
	batchSize     = 128
	steam64Base   = 76561197960265728
	maxAccountID  = 1<<32 - 1
)

type statEvent struct {
	id                                                uint64
	name                                              string
	points, common, special, headshot, revive, finale int
	sessionCounter                                    int
	mapName                                           string
	hasSession                                        bool
	isMapStart                                        bool
}

func decodeHexName(raw string) (string, bool) {
	if raw == "-" {
		return "", true
	}
	var decoded [128]byte
	if len(raw) == 0 || len(raw) > 2*len(decoded) {
		return "", false
	}
	size, err := hex.Decode(decoded[:], []byte(raw))
	if err != nil || !utf8.Valid(decoded[:size]) || bytes.IndexByte(decoded[:size], 0) >= 0 {
		return "", false
	}
	return string(decoded[:size]), true
}

func parseStatFields(kind, id, name, flag string) (statEvent, bool) {
	var event statEvent
	if (flag != "0" && flag != "1") || len(id) != 17 || id[0] != '7' {
		return event, false
	}
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil || n <= steam64Base || n > steam64Base+maxAccountID {
		return event, false
	}
	event.id = n
	decodedName, ok := decodeHexName(name)
	if !ok {
		return event, false
	}
	event.name = decodedName
	switch kind {
	case "seen":
	case "common":
		event.common, event.points = 1, 1
	case "special":
		event.special, event.points = 1, 5
	case "revive":
		event.revive, event.points = 1, 5
	case "finale":
		event.finale, event.points = 1, 25
	default:
		return event, false
	}
	if flag == "1" {
		if event.common+event.special == 0 {
			return event, false
		}
		event.headshot = 1
		event.points++
	}
	return event, true
}

func parseStat(line string) (statEvent, bool) {
	if rest, ok := strings.CutPrefix(line, statsPrefix+" "); ok {
		kind, rest, _ := strings.Cut(rest, " ")
		id, rest, _ := strings.Cut(rest, " ")
		name, flag, _ := strings.Cut(rest, " ")
		return parseStatFields(kind, id, name, flag)
	}
	if rest, ok := strings.CutPrefix(line, statsPrefixV2+" "); ok {
		kind, rest, _ := strings.Cut(rest, " ")
		counterStr, rest, _ := strings.Cut(rest, " ")
		counter, err := strconv.Atoi(counterStr)
		if err != nil || counter < 0 {
			return statEvent{}, false
		}
		if kind == "mapstart" {
			mapName, ok := decodeHexName(rest)
			if !ok || mapName == "" {
				return statEvent{}, false
			}
			return statEvent{
				sessionCounter: counter,
				mapName:        mapName,
				isMapStart:     true,
			}, true
		}
		id, rest, _ := strings.Cut(rest, " ")
		name, flag, _ := strings.Cut(rest, " ")
		event, ok := parseStatFields(kind, id, name, flag)
		if !ok {
			return statEvent{}, false
		}
		event.sessionCounter = counter
		event.hasSession = true
		return event, true
	}
	return statEvent{}, false
}

type sessionKey struct {
	counter int
	steamID uint64
}

var l4d2Campaigns = []struct {
	name string
	maps []string
}{
	{"Dead Center", []string{"c1m1_hotel", "c1m2_streets", "c1m3_mall", "c1m4_atrium"}},
	{"Dark Carnival", []string{"c2m1_highway", "c2m2_fairgrounds", "c2m3_coaster", "c2m4_barns", "c2m5_concert"}},
	{"Swamp Fever", []string{"c3m1_plankcountry", "c3m2_swamp", "c3m3_shantytown", "c3m4_plantation"}},
	{"Hard Rain", []string{"c4m1_milltown_a", "c4m2_sugarmill_a", "c4m3_sugarmill_b", "c4m4_milltown_b", "c4m5_milltown_escape"}},
	{"The Parish", []string{"c5m1_waterfront", "c5m2_park", "c5m3_cemetery", "c5m4_quarter", "c5m5_bridge"}},
	{"The Passing", []string{"c6m1_riverbank", "c6m2_bedlam", "c6m3_port"}},
	{"The Sacrifice", []string{"c7m1_docks", "c7m2_barge", "c7m3_port"}},
	{"No Mercy", []string{"c8m1_apartment", "c8m2_subway", "c8m3_sewers", "c8m4_interior", "c8m5_rooftop"}},
	{"Crash Course", []string{"c9m1_alleys", "c9m2_lots"}},
	{"Death Toll", []string{"c10m1_caves", "c10m2_drainage", "c10m3_ranchhouse", "c10m4_mainstreet", "c10m5_houseboat"}},
	{"Dead Air", []string{"c11m1_greenhouse", "c11m2_offices", "c11m3_garage", "c11m4_terminal", "c11m5_runway"}},
	{"Blood Harvest", []string{"c12m1_hilltop", "c12m2_traintunnel", "c12m3_bridge", "c12m4_barn", "c12m5_cornfield"}},
	{"Cold Stream", []string{"c13m1_alpinecreek", "c13m2_southpinestream", "c13m3_memorialbridge", "c13m4_cutthroatcreek"}},
	{"The Last Stand", []string{"c14m1_junkyard", "c14m2_lighthouse"}},
}

type statsStore struct {
	db             *sql.DB
	queue          chan statEvent
	done           chan struct{}
	mu             sync.Mutex
	closed         bool
	dropped        atomic.Uint64
	sessionMu      sync.Mutex
	mapSessions    map[int]string
	activeSessions map[sessionKey]int64
}

func openStats(path string) (*statsStore, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(250)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var journal string
	if err = db.QueryRow("PRAGMA journal_mode=WAL").Scan(&journal); err != nil || journal != "wal" {
		db.Close()
		if err == nil {
			err = fmt.Errorf("unexpected journal mode %q", journal)
		}
		return nil, fmt.Errorf("enable SQLite WAL: %w", err)
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS players (
		steam_id INTEGER PRIMARY KEY, name TEXT NOT NULL,
		points INTEGER NOT NULL, common_kills INTEGER NOT NULL,
		special_kills INTEGER NOT NULL, headshots INTEGER NOT NULL,
		revives INTEGER NOT NULL, campaigns INTEGER NOT NULL,
		last_seen INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS players_rank ON players (points DESC, steam_id ASC);
	CREATE TABLE IF NOT EXISTS sm_admins (
		steam2 TEXT PRIMARY KEY,
		steam_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL DEFAULT '',
		flags TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS public_settings (id INTEGER PRIMARY KEY CHECK(id=1), settings TEXT NOT NULL);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS campaigns (
		id   INTEGER PRIMARY KEY,
		name TEXT NOT NULL UNIQUE
	);
	CREATE TABLE IF NOT EXISTS campaign_maps (
		id          INTEGER PRIMARY KEY,
		campaign_id INTEGER REFERENCES campaigns(id),
		map_name    TEXT NOT NULL UNIQUE,
		position    INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS player_sessions (
		id             INTEGER PRIMARY KEY,
		steam_id       INTEGER NOT NULL,
		map_id         INTEGER REFERENCES campaign_maps(id),
		map_name       TEXT NOT NULL,
		started_at     INTEGER NOT NULL,
		ended_at       INTEGER NOT NULL,
		points         INTEGER NOT NULL DEFAULT 0,
		common_kills   INTEGER NOT NULL DEFAULT 0,
		special_kills  INTEGER NOT NULL DEFAULT 0,
		headshots      INTEGER NOT NULL DEFAULT 0,
		revives        INTEGER NOT NULL DEFAULT 0,
		finales        INTEGER NOT NULL DEFAULT 0,
		name           TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_sessions_steam ON player_sessions(steam_id, ended_at DESC);
	CREATE INDEX IF NOT EXISTS idx_sessions_map ON player_sessions(map_id);`); err != nil {
		db.Close()
		return nil, err
	}
	for _, c := range l4d2Campaigns {
		if _, err := db.Exec(`INSERT OR IGNORE INTO campaigns (name) VALUES (?)`, c.name); err != nil {
			db.Close()
			return nil, err
		}
		var campaignID int64
		if err := db.QueryRow(`SELECT id FROM campaigns WHERE name = ?`, c.name).Scan(&campaignID); err != nil {
			db.Close()
			return nil, err
		}
		for pos, m := range c.maps {
			if _, err := db.Exec(`INSERT OR IGNORE INTO campaign_maps (campaign_id, map_name, position) VALUES (?, ?, ?)`, campaignID, m, pos+1); err != nil {
				db.Close()
				return nil, err
			}
		}
	}
	hasLastSeen, err := tableHasColumn(db, "players", "last_seen")
	if err != nil {
		db.Close()
		return nil, err
	}
	if !hasLastSeen {
		if _, err := db.Exec(`ALTER TABLE players ADD COLUMN last_seen INTEGER NOT NULL DEFAULT 0`); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS players_history ON players (last_seen DESC, points DESC, steam_id ASC);`); err != nil {
		db.Close()
		return nil, err
	}
	store := &statsStore{
		db:             db,
		queue:          make(chan statEvent, queueSize),
		done:           make(chan struct{}),
		mapSessions:    make(map[int]string),
		activeSessions: make(map[sessionKey]int64),
	}
	go store.writeLoop()
	return store, nil
}

func tableHasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *statsStore) clearActiveSessions() {
	s.sessionMu.Lock()
	clear(s.mapSessions)
	clear(s.activeSessions)
	s.sessionMu.Unlock()
}

func (s *statsStore) offer(line string) {
	if event, ok := parseStat(line); ok {
		if event.isMapStart {
			s.sessionMu.Lock()
			s.mapSessions[event.sessionCounter] = event.mapName
			s.sessionMu.Unlock()
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed {
			select {
			case s.queue <- event:
				return
			default:
			}
		}
	}
	s.dropped.Add(1)
}

func (s *statsStore) writeLoop() {
	defer close(s.done)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var events [batchSize]statEvent
	batch := events[:0]
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := s.writeBatch(batch); err != nil {
			s.dropped.Add(uint64(len(batch)))
			log.Printf("could not save %d ranking events: %v", len(batch), err)
		}
		clear(batch)
		batch = batch[:0]
	}
	for {
		select {
		case event, ok := <-s.queue:
			if !ok {
				flush()
				return
			}
			batch = append(batch, event)
			if len(batch) == len(events) {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (s *statsStore) writeBatch(batch []statEvent) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO players
		(steam_id, name, points, common_kills, special_kills, headshots, revives, campaigns, last_seen)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(steam_id) DO UPDATE SET
		name = coalesce(nullif(excluded.name, ''), players.name),
		points = players.points + excluded.points,
		common_kills = players.common_kills + excluded.common_kills,
		special_kills = players.special_kills + excluded.special_kills,
		headshots = players.headshots + excluded.headshots,
		revives = players.revives + excluded.revives,
		campaigns = players.campaigns + excluded.campaigns,
		last_seen = max(players.last_seen, excluded.last_seen)`)
	if err != nil {
		return err
	}
	for _, event := range batch {
		if _, err := stmt.ExecContext(ctx, event.id, event.name, event.points, event.common, event.special, event.headshot, event.revive, event.finale, now); err != nil {
			return err
		}
		if !event.hasSession {
			continue
		}
		s.sessionMu.Lock()
		mapName := s.mapSessions[event.sessionCounter]
		key := sessionKey{counter: event.sessionCounter, steamID: event.id}
		sessionID, hasActive := s.activeSessions[key]
		s.sessionMu.Unlock()
		if mapName == "" {
			continue
		}
		if !hasActive {
			var mapID sql.NullInt64
			err := tx.QueryRowContext(ctx, `SELECT id FROM campaign_maps WHERE map_name = ?`, mapName).Scan(&mapID)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO player_sessions
				(steam_id, map_id, map_name, started_at, ended_at, points, common_kills, special_kills, headshots, revives, finales, name)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				event.id, mapID, mapName, now, now, event.points, event.common, event.special, event.headshot, event.revive, event.finale, event.name)
			if err != nil {
				return err
			}
			sessionID, err = res.LastInsertId()
			if err != nil {
				return err
			}
			s.sessionMu.Lock()
			s.activeSessions[key] = sessionID
			s.sessionMu.Unlock()
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE player_sessions SET
				ended_at = max(ended_at, ?),
				points = points + ?,
				common_kills = common_kills + ?,
				special_kills = special_kills + ?,
				headshots = headshots + ?,
				revives = revives + ?,
				finales = finales + ?,
				name = coalesce(nullif(?, ''), name)
				WHERE id = ?`,
				now, event.points, event.common, event.special, event.headshot, event.revive, event.finale, event.name, sessionID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *statsStore) close() error {
	s.mu.Lock()
	s.closed = true
	close(s.queue)
	s.mu.Unlock()
	<-s.done
	return s.db.Close()
}

type rankedPlayer struct {
	Rank      int    `json:"rank"`
	SteamID   string `json:"steam_id"`
	Name      string `json:"name"`
	Points    int64  `json:"points"`
	Common    int64  `json:"common_kills"`
	Special   int64  `json:"special_kills"`
	Headshots int64  `json:"headshots"`
	Revives   int64  `json:"revives"`
	Campaigns int64  `json:"campaigns"`
}

func (s *statsStore) rankings(ctx context.Context) ([]rankedPlayer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT steam_id, name, points, common_kills,
		special_kills, headshots, revives, campaigns FROM players
		ORDER BY points DESC, steam_id ASC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	players := make([]rankedPlayer, 0, 100)
	for rows.Next() {
		p := rankedPlayer{Rank: len(players) + 1}
		if err := rows.Scan(&p.SteamID, &p.Name, &p.Points, &p.Common, &p.Special, &p.Headshots, &p.Revives, &p.Campaigns); err != nil {
			return nil, err
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

type historyPlayer struct {
	SteamID  string `json:"steam_id"`
	Steam2   string `json:"steam2"`
	Name     string `json:"name"`
	Points   int64  `json:"points"`
	LastSeen int64  `json:"last_seen"`
}

func (s *statsStore) playerHistory(ctx context.Context) ([]historyPlayer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT steam_id, name, points, last_seen FROM players
		ORDER BY last_seen DESC, points DESC, steam_id ASC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	players := make([]historyPlayer, 0, 64)
	for rows.Next() {
		var p historyPlayer
		if err := rows.Scan(&p.SteamID, &p.Name, &p.Points, &p.LastSeen); err != nil {
			return nil, err
		}
		if s2, s64, ok := parseSteamIdentity(p.SteamID); ok {
			p.SteamID = s64
			p.Steam2 = s2
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

type serverTotals struct {
	Available         bool   `json:"available"`
	TrackedPlayers    int64  `json:"tracked_players"`
	Active24h         int64  `json:"active_24h"`
	Active7d          int64  `json:"active_7d"`
	TotalPoints       int64  `json:"total_points"`
	TotalCommonKills  int64  `json:"total_common_kills"`
	TotalSpecialKills int64  `json:"total_special_kills"`
	TotalHeadshots    int64  `json:"total_headshots"`
	TotalRevives      int64  `json:"total_revives"`
	TotalCampaigns    int64  `json:"total_campaigns"`
	DroppedEvents     uint64 `json:"dropped_events"`
}

func (s *statsStore) serverTotals(ctx context.Context) (serverTotals, error) {
	if s == nil || s.db == nil {
		return serverTotals{Available: false}, nil
	}
	now := time.Now().Unix()
	var out serverTotals
	err := s.db.QueryRowContext(
		ctx,
		`SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN last_seen >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN last_seen >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(points), 0),
			COALESCE(SUM(common_kills), 0),
			COALESCE(SUM(special_kills), 0),
			COALESCE(SUM(headshots), 0),
			COALESCE(SUM(revives), 0),
			COALESCE(SUM(campaigns), 0)
		FROM players`,
		now-86400,
		now-7*86400,
	).Scan(
		&out.TrackedPlayers,
		&out.Active24h,
		&out.Active7d,
		&out.TotalPoints,
		&out.TotalCommonKills,
		&out.TotalSpecialKills,
		&out.TotalHeadshots,
		&out.TotalRevives,
		&out.TotalCampaigns,
	)
	if err != nil {
		return serverTotals{Available: false}, err
	}
	out.Available = true
	out.DroppedEvents = s.dropped.Load()
	return out, nil
}

type campaignMapInfo struct {
	ID       int64  `json:"id"`
	MapName  string `json:"map_name"`
	Position int    `json:"position"`
}

type campaignInfo struct {
	ID   int64             `json:"id"`
	Name string            `json:"name"`
	Maps []campaignMapInfo `json:"maps"`
}

func (s *statsStore) campaigns(ctx context.Context) ([]campaignInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM campaigns ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []campaignInfo
	idxByID := make(map[int64]int)
	for rows.Next() {
		var c campaignInfo
		if err := rows.Scan(&c.ID, &c.Name); err != nil {
			return nil, err
		}
		idxByID[c.ID] = len(out)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	mapRows, err := s.db.QueryContext(ctx, `SELECT id, campaign_id, map_name, position FROM campaign_maps ORDER BY campaign_id ASC, position ASC`)
	if err != nil {
		return nil, err
	}
	defer mapRows.Close()
	for mapRows.Next() {
		var m campaignMapInfo
		var campaignID int64
		if err := mapRows.Scan(&m.ID, &campaignID, &m.MapName, &m.Position); err != nil {
			return nil, err
		}
		if idx, ok := idxByID[campaignID]; ok {
			out[idx].Maps = append(out[idx].Maps, m)
		}
	}
	return out, mapRows.Err()
}

func (s *statsStore) filteredRankings(ctx context.Context, campaignID int64, mapName string) ([]rankedPlayer, error) {
	var query string
	var arg any
	if mapName != "" {
		query = `SELECT ps.steam_id,
			COALESCE(NULLIF(MAX(ps.name), ''), CAST(ps.steam_id AS TEXT)) AS name,
			SUM(ps.points) AS points,
			SUM(ps.common_kills) AS common_kills,
			SUM(ps.special_kills) AS special_kills,
			SUM(ps.headshots) AS headshots,
			SUM(ps.revives) AS revives,
			SUM(ps.finales) AS campaigns
			FROM player_sessions ps
			WHERE ps.map_name = ?
			GROUP BY ps.steam_id
			ORDER BY points DESC, ps.steam_id ASC
			LIMIT 100`
		arg = mapName
	} else if campaignID > 0 {
		query = `SELECT ps.steam_id,
			COALESCE(NULLIF(MAX(ps.name), ''), CAST(ps.steam_id AS TEXT)) AS name,
			SUM(ps.points) AS points,
			SUM(ps.common_kills) AS common_kills,
			SUM(ps.special_kills) AS special_kills,
			SUM(ps.headshots) AS headshots,
			SUM(ps.revives) AS revives,
			SUM(ps.finales) AS campaigns
			FROM player_sessions ps
			JOIN campaign_maps cm ON ps.map_id = cm.id
			WHERE cm.campaign_id = ?
			GROUP BY ps.steam_id
			ORDER BY points DESC, ps.steam_id ASC
			LIMIT 100`
		arg = campaignID
	} else {
		return s.rankings(ctx)
	}

	rows, err := s.db.QueryContext(ctx, query, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	players := make([]rankedPlayer, 0, 100)
	for rows.Next() {
		p := rankedPlayer{Rank: len(players) + 1}
		if err := rows.Scan(&p.SteamID, &p.Name, &p.Points, &p.Common, &p.Special, &p.Headshots, &p.Revives, &p.Campaigns); err != nil {
			return nil, err
		}
		players = append(players, p)
	}
	return players, rows.Err()
}
