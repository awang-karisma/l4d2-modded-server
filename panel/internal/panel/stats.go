package panel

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
	statsPrefixV2 = "[L4D2STATS/2]"
	queueSize     = 2048
	batchSize     = 128
	steam64Base   = 76561197960265728
	maxAccountID  = 1<<32 - 1
)

type statEvent struct {
	id             uint64
	name           string
	points         int
	common         int
	headshot       int
	smoker         int
	boomer         int
	hunter         int
	spitter        int
	jockey         int
	charger        int
	tank           int
	witch          int
	medkits        int
	pills          int
	adrenaline     int
	defibs         int
	incaps         int
	deaths         int
	ffDamage       int
	revive         int
	finale         int
	sessionCounter int
	mapName        string
	isMapStart     bool
	isMapEnd       bool
	endedAt        int64
	run            *mapRun
}

// detailStatColumns are the per-category counters that players and
// player_sessions share after their summary counters, in protocol order.
var detailStatColumns = []string{
	"smoker_kills", "boomer_kills", "hunter_kills", "spitter_kills",
	"jockey_kills", "charger_kills", "tank_kills", "witch_kills",
	"medkits", "pills", "adrenaline", "defibs",
	"incaps", "deaths", "ff_damage",
}

// detailStatColumnList formats every detail column with format, where each %s
// is the column name, and joins the results with sep.
func detailStatColumnList(format, sep string) string {
	parts := make([]string, len(detailStatColumns))
	for i, col := range detailStatColumns {
		parts[i] = strings.ReplaceAll(format, "%s", col)
	}
	return strings.Join(parts, sep)
}

// accumulateColumns returns "col = table.col + excluded.col" for each column
// and every detail column, for use in an upsert.
func accumulateColumns(table string, columns ...string) string {
	parts := make([]string, 0, len(columns)+len(detailStatColumns))
	for _, col := range append(columns, detailStatColumns...) {
		parts = append(parts, fmt.Sprintf("%[2]s = %[1]s.%[2]s + excluded.%[2]s", table, col))
	}
	return strings.Join(parts, ",\n\t\t")
}

func sqlPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

var (
	playerUpsertSQL = `INSERT INTO players
		(steam_id, name, points, common_kills, special_kills, headshots, revives, campaigns, last_seen,
		` + detailStatColumnList("%s", ", ") + `)
		VALUES (` + sqlPlaceholders(9+len(detailStatColumns)) + `)
		ON CONFLICT(steam_id) DO UPDATE SET
		name = coalesce(nullif(excluded.name, ''), players.name),
		last_seen = max(players.last_seen, excluded.last_seen),
		` + accumulateColumns("players", "points", "common_kills", "special_kills", "headshots", "revives", "campaigns")

	playerSessionUpsertSQL = `INSERT INTO player_sessions
		(steam_id, map_id, map_name, started_at, ended_at, points, common_kills, special_kills, headshots, revives, finales, name,
		` + detailStatColumnList("%s", ", ") + `, game_session_id)
		VALUES (?, (SELECT map_id FROM game_sessions WHERE id = ?), ` + sqlPlaceholders(11+len(detailStatColumns)) + `)
		ON CONFLICT(game_session_id, steam_id) DO UPDATE SET
		ended_at = max(player_sessions.ended_at, excluded.ended_at),
		name = coalesce(nullif(excluded.name, ''), player_sessions.name),
		` + accumulateColumns("player_sessions", "points", "common_kills", "special_kills", "headshots", "revives", "finales")

	// rankedPlayerColumns follows the column order scanRankedPlayers expects.
	rankedPlayerColumns = `steam_id, name, points, common_kills, special_kills, headshots, revives, campaigns,
		` + detailStatColumnList("%s", ", ")

	sessionRankedPlayerColumns = `steam_id, COALESCE(NULLIF(name, ''), CAST(steam_id AS TEXT)),
		points, common_kills, special_kills, headshots, revives, finales,
		` + detailStatColumnList("%s", ", ")

	summedSessionPlayerColumns = `ps.steam_id,
		COALESCE(NULLIF(MAX(ps.name), ''), CAST(ps.steam_id AS TEXT)) AS name,
		SUM(ps.points) AS points,
		SUM(ps.common_kills) AS common_kills,
		SUM(ps.special_kills) AS special_kills,
		SUM(ps.headshots) AS headshots,
		SUM(ps.revives) AS revives,
		SUM(ps.finales) AS campaigns,
		` + detailStatColumnList("SUM(ps.%s) AS %s", ",\n\t\t")
)

// detailStats returns the event's detail counters in detailStatColumns order.
func (e statEvent) detailStats() []any {
	return []any{
		e.smoker, e.boomer, e.hunter, e.spitter, e.jockey, e.charger, e.tank, e.witch,
		e.medkits, e.pills, e.adrenaline, e.defibs, e.incaps, e.deaths, e.ffDamage,
	}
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

func parseSteam64(id string) (uint64, bool) {
	if len(id) != 17 || id[0] != '7' {
		return 0, false
	}
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil || n <= steam64Base || n > steam64Base+maxAccountID {
		return 0, false
	}
	return n, true
}

func parseFlush(counter int, rest string) (statEvent, bool) {
	id, rest, ok := strings.Cut(rest, " ")
	if !ok {
		return statEvent{}, false
	}
	steamID, ok := parseSteam64(id)
	if !ok {
		return statEvent{}, false
	}
	name, csvStr, ok := strings.Cut(rest, " ")
	if !ok {
		return statEvent{}, false
	}
	decodedName, ok := decodeHexName(name)
	if !ok {
		return statEvent{}, false
	}
	parts := strings.Split(csvStr, ",")
	if len(parts) != 19 {
		return statEvent{}, false
	}
	var vals [19]int
	for i, part := range parts {
		v, err := strconv.Atoi(part)
		if err != nil || v < 0 {
			return statEvent{}, false
		}
		vals[i] = v
	}
	special := vals[2] + vals[3] + vals[4] + vals[5] + vals[6] + vals[7] + vals[8] + vals[9]
	points := vals[0]*1 + vals[1]*1 + special*5 + vals[17]*5 + vals[18]*25
	return statEvent{
		id:             steamID,
		name:           decodedName,
		points:         points,
		common:         vals[0],
		headshot:       vals[1],
		smoker:         vals[2],
		boomer:         vals[3],
		hunter:         vals[4],
		spitter:        vals[5],
		jockey:         vals[6],
		charger:        vals[7],
		tank:           vals[8],
		witch:          vals[9],
		medkits:        vals[10],
		pills:          vals[11],
		adrenaline:     vals[12],
		defibs:         vals[13],
		incaps:         vals[14],
		deaths:         vals[15],
		ffDamage:       vals[16],
		revive:         vals[17],
		finale:         vals[18],
		sessionCounter: counter,
	}, true
}

func parseStat(line string) (statEvent, bool) {
	rest, ok := strings.CutPrefix(line, statsPrefixV2+" ")
	if !ok {
		return statEvent{}, false
	}
	kind, rest, ok := strings.Cut(rest, " ")
	if !ok {
		return statEvent{}, false
	}
	counterStr, tail, hasTail := strings.Cut(rest, " ")
	counter, err := strconv.Atoi(counterStr)
	if err != nil || counter < 0 {
		return statEvent{}, false
	}
	switch kind {
	case "mapend":
		if hasTail || counter == 0 {
			return statEvent{}, false
		}
		return statEvent{
			sessionCounter: counter,
			isMapEnd:       true,
		}, true
	case "mapstart":
		if !hasTail {
			return statEvent{}, false
		}
		mapName, ok := decodeHexName(tail)
		if !ok || mapName == "" {
			return statEvent{}, false
		}
		return statEvent{
			sessionCounter: counter,
			mapName:        mapName,
			isMapStart:     true,
		}, true
	case "flush":
		if !hasTail {
			return statEvent{}, false
		}
		return parseFlush(counter, tail)
	case "seen":
		if !hasTail {
			return statEvent{}, false
		}
		id, hexName, ok := strings.Cut(tail, " ")
		if !ok {
			return statEvent{}, false
		}
		steamID, ok := parseSteam64(id)
		if !ok {
			return statEvent{}, false
		}
		name, ok := decodeHexName(hexName)
		if !ok {
			return statEvent{}, false
		}
		return statEvent{
			id:             steamID,
			name:           name,
			sessionCounter: counter,
		}, true
	default:
		return statEvent{}, false
	}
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

type mapRun struct {
	counter   int
	mapName   string
	startedAt int64
	id        atomic.Int64 // written only by the writer, and published after commit
}

type statsStore struct {
	db         *sql.DB
	queue      chan statEvent
	done       chan struct{}
	mu         sync.Mutex
	closed     bool
	dropped    atomic.Uint64
	sessionMu  sync.Mutex
	currentRun *mapRun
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
	if err := migrateStats(db); err != nil {
		db.Close()
		return nil, err
	}
	store := &statsStore{
		db:    db,
		queue: make(chan statEvent, queueSize),
		done:  make(chan struct{}),
	}
	go store.writeLoop()
	return store, nil
}

// migrateStats enables WAL, creates the schema and brings older databases up to date.
func migrateStats(db *sql.DB) error {
	var journal string
	if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&journal); err != nil || journal != "wal" {
		if err == nil {
			err = fmt.Errorf("unexpected journal mode %q", journal)
		}
		return fmt.Errorf("enable SQLite WAL: %w", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS players (
		steam_id INTEGER PRIMARY KEY, name TEXT NOT NULL,
		points INTEGER NOT NULL, common_kills INTEGER NOT NULL,
		special_kills INTEGER NOT NULL, headshots INTEGER NOT NULL,
		revives INTEGER NOT NULL, campaigns INTEGER NOT NULL,
		last_seen INTEGER NOT NULL DEFAULT 0,
		` + detailStatColumnList("%s INTEGER NOT NULL DEFAULT 0", ",\n\t\t") + `
	);
	CREATE INDEX IF NOT EXISTS players_rank ON players (points DESC, steam_id ASC);
	CREATE TABLE IF NOT EXISTS sm_admins (
		steam2 TEXT PRIMARY KEY,
		steam_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL DEFAULT '',
		flags TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS public_settings (id INTEGER PRIMARY KEY CHECK(id=1), settings TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS game_config_overrides (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS game_setup (id INTEGER PRIMARY KEY CHECK(id=1));
	CREATE TABLE IF NOT EXISTS plugin_configs (
		path       TEXT PRIMARY KEY,
		content    TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);`); err != nil {
		return err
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
		name           TEXT NOT NULL DEFAULT '',
		` + detailStatColumnList("%s INTEGER NOT NULL DEFAULT 0", ",\n\t\t") + `
	);
	CREATE INDEX IF NOT EXISTS idx_sessions_steam ON player_sessions(steam_id, ended_at DESC);
	CREATE INDEX IF NOT EXISTS idx_sessions_map ON player_sessions(map_id);
	CREATE TABLE IF NOT EXISTS game_sessions (
		id INTEGER PRIMARY KEY,
		map_name TEXT NOT NULL,
		map_id INTEGER REFERENCES campaign_maps(id),
		started_at INTEGER NOT NULL,
		ended_at INTEGER
	);
	CREATE INDEX IF NOT EXISTS idx_game_sessions_started ON game_sessions(started_at DESC, id DESC);`); err != nil {
		return err
	}
	for _, c := range l4d2Campaigns {
		if _, err := db.Exec(`INSERT OR IGNORE INTO campaigns (name) VALUES (?)`, c.name); err != nil {
			return err
		}
		var campaignID int64
		if err := db.QueryRow(`SELECT id FROM campaigns WHERE name = ?`, c.name).Scan(&campaignID); err != nil {
			return err
		}
		for pos, m := range c.maps {
			if _, err := db.Exec(`INSERT OR IGNORE INTO campaign_maps (campaign_id, map_name, position) VALUES (?, ?, ?)`, campaignID, m, pos+1); err != nil {
				return err
			}
		}
	}
	addColumn := func(table, column, ddl string) error {
		has, err := tableHasColumn(db, table, column)
		if err != nil || has {
			return err
		}
		_, err = db.Exec(ddl)
		return err
	}
	if err := addColumn("players", "last_seen", `ALTER TABLE players ADD COLUMN last_seen INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	for _, table := range []string{"players", "player_sessions"} {
		var b strings.Builder
		for _, col := range detailStatColumns {
			fmt.Fprintf(&b, "ALTER TABLE %s ADD COLUMN %s INTEGER NOT NULL DEFAULT 0;\n", table, col)
		}
		if err := addColumn(table, detailStatColumns[0], b.String()); err != nil {
			return err
		}
	}
	if err := addColumn("player_sessions", "game_session_id", `ALTER TABLE player_sessions ADD COLUMN game_session_id INTEGER REFERENCES game_sessions(id)`); err != nil {
		return err
	}
	if err := addColumn("game_sessions", "ended_at", `ALTER TABLE game_sessions ADD COLUMN ended_at INTEGER`); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_player_sessions_game_player ON player_sessions(game_session_id, steam_id)`); err != nil {
		return err
	}
	_, err := db.Exec(`CREATE INDEX IF NOT EXISTS players_history ON players (last_seen DESC, points DESC, steam_id ASC);`)
	return err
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
	run := s.currentRun
	s.currentRun = nil
	s.sessionMu.Unlock()
	if run != nil {
		s.enqueueMapEnd(run, time.Now().Unix())
	}
}

func (s *statsStore) activeGameID() int64 {
	s.sessionMu.Lock()
	run := s.currentRun
	s.sessionMu.Unlock()
	if run == nil {
		return 0
	}
	return run.id.Load()
}

func (s *statsStore) enqueueMapEnd(run *mapRun, endedAt int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		select {
		case s.queue <- statEvent{isMapEnd: true, run: run, endedAt: endedAt}:
			return
		default:
		}
	}
	s.dropped.Add(1)
}

func (s *statsStore) offer(line string) {
	if event, ok := parseStat(line); ok {
		if event.isMapStart {
			now := time.Now().Unix()
			s.sessionMu.Lock()
			prev := s.currentRun
			s.currentRun = &mapRun{counter: event.sessionCounter, mapName: event.mapName, startedAt: now}
			s.sessionMu.Unlock()
			if prev != nil {
				s.enqueueMapEnd(prev, now)
			}
			return
		}
		if event.isMapEnd {
			s.sessionMu.Lock()
			var run *mapRun
			if s.currentRun != nil && s.currentRun.counter == event.sessionCounter {
				run = s.currentRun
				s.currentRun = nil
			}
			s.sessionMu.Unlock()
			if run != nil {
				s.enqueueMapEnd(run, time.Now().Unix())
			}
			return
		}
		s.sessionMu.Lock()
		if s.currentRun != nil && s.currentRun.counter == event.sessionCounter {
			event.run = s.currentRun
		}
		s.sessionMu.Unlock()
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
	stmt, err := tx.PrepareContext(ctx, playerUpsertSQL)
	if err != nil {
		return err
	}
	var pendingRuns map[*mapRun]int64
	var sessionStmt *sql.Stmt
	for _, event := range batch {
		if event.isMapEnd {
			if event.run == nil {
				continue
			}
			gameID := event.run.id.Load()
			if gameID == 0 {
				gameID = pendingRuns[event.run]
			}
			if gameID == 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE game_sessions
				SET ended_at = max(COALESCE(ended_at, 0), started_at, ?)
				WHERE id = ?`, event.endedAt, gameID); err != nil {
				return err
			}
			continue
		}
		specialKills := event.smoker + event.boomer + event.hunter + event.spitter + event.jockey + event.charger + event.tank + event.witch
		args := append([]any{event.id, event.name, event.points, event.common, specialKills, event.headshot, event.revive, event.finale, now}, event.detailStats()...)
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return err
		}

		if event.run == nil {
			continue
		}
		run := event.run
		gameID := run.id.Load()
		if gameID == 0 {
			gameID = pendingRuns[run]
		}
		if gameID == 0 {
			res, err := tx.ExecContext(ctx, `INSERT INTO game_sessions (map_name, map_id, started_at)
				VALUES (?, (SELECT id FROM campaign_maps WHERE map_name = ?), ?)`, run.mapName, run.mapName, run.startedAt)
			if err != nil {
				return err
			}
			gameID, err = res.LastInsertId()
			if err != nil {
				return err
			}
			if pendingRuns == nil {
				pendingRuns = make(map[*mapRun]int64)
			}
			pendingRuns[run] = gameID
		}
		if sessionStmt == nil {
			sessionStmt, err = tx.PrepareContext(ctx, playerSessionUpsertSQL)
			if err != nil {
				return err
			}
		}
		args = append([]any{event.id, gameID, run.mapName, now, now, event.points, event.common, specialKills, event.headshot, event.revive, event.finale, event.name}, event.detailStats()...)
		if _, err := sessionStmt.ExecContext(ctx, append(args, gameID)...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for run, id := range pendingRuns {
		run.id.Store(id)
	}
	return nil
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
	Rank       int    `json:"rank"`
	SteamID    string `json:"steam_id"`
	Name       string `json:"name"`
	Points     int64  `json:"points"`
	Common     int64  `json:"common_kills"`
	Special    int64  `json:"special_kills"`
	Headshots  int64  `json:"headshots"`
	Revives    int64  `json:"revives"`
	Campaigns  int64  `json:"campaigns"`
	Smoker     int64  `json:"smoker_kills"`
	Boomer     int64  `json:"boomer_kills"`
	Hunter     int64  `json:"hunter_kills"`
	Spitter    int64  `json:"spitter_kills"`
	Jockey     int64  `json:"jockey_kills"`
	Charger    int64  `json:"charger_kills"`
	Tank       int64  `json:"tank_kills"`
	Witch      int64  `json:"witch_kills"`
	Medkits    int64  `json:"medkits"`
	Pills      int64  `json:"pills"`
	Adrenaline int64  `json:"adrenaline"`
	Defibs     int64  `json:"defibs"`
	Incaps     int64  `json:"incaps"`
	Deaths     int64  `json:"deaths"`
	FFDamage   int64  `json:"ff_damage"`
}

func scanRankedPlayers(rows *sql.Rows) ([]rankedPlayer, error) {
	players := make([]rankedPlayer, 0, 100)
	for rows.Next() {
		p := rankedPlayer{Rank: len(players) + 1}
		if err := rows.Scan(
			&p.SteamID, &p.Name, &p.Points, &p.Common, &p.Special, &p.Headshots, &p.Revives, &p.Campaigns,
			&p.Smoker, &p.Boomer, &p.Hunter, &p.Spitter, &p.Jockey, &p.Charger, &p.Tank, &p.Witch,
			&p.Medkits, &p.Pills, &p.Adrenaline, &p.Defibs, &p.Incaps, &p.Deaths, &p.FFDamage,
		); err != nil {
			return nil, err
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

func (s *statsStore) rankings(ctx context.Context) ([]rankedPlayer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+rankedPlayerColumns+` FROM players
		ORDER BY points DESC, steam_id ASC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRankedPlayers(rows)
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
	TotalSmokerKills  int64  `json:"total_smoker_kills"`
	TotalBoomerKills  int64  `json:"total_boomer_kills"`
	TotalHunterKills  int64  `json:"total_hunter_kills"`
	TotalSpitterKills int64  `json:"total_spitter_kills"`
	TotalJockeyKills  int64  `json:"total_jockey_kills"`
	TotalChargerKills int64  `json:"total_charger_kills"`
	TotalTankKills    int64  `json:"total_tank_kills"`
	TotalWitchKills   int64  `json:"total_witch_kills"`
	TotalMedkits      int64  `json:"total_medkits"`
	TotalPills        int64  `json:"total_pills"`
	TotalAdrenaline   int64  `json:"total_adrenaline"`
	TotalDefibs       int64  `json:"total_defibs"`
	TotalIncaps       int64  `json:"total_incaps"`
	TotalDeaths       int64  `json:"total_deaths"`
	TotalFFDamage     int64  `json:"total_ff_damage"`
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
			COALESCE(SUM(campaigns), 0),
			`+detailStatColumnList("COALESCE(SUM(%s), 0)", ",\n\t\t\t")+`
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
		&out.TotalSmokerKills,
		&out.TotalBoomerKills,
		&out.TotalHunterKills,
		&out.TotalSpitterKills,
		&out.TotalJockeyKills,
		&out.TotalChargerKills,
		&out.TotalTankKills,
		&out.TotalWitchKills,
		&out.TotalMedkits,
		&out.TotalPills,
		&out.TotalAdrenaline,
		&out.TotalDefibs,
		&out.TotalIncaps,
		&out.TotalDeaths,
		&out.TotalFFDamage,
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
	var filter string
	var arg any
	switch {
	case mapName != "":
		filter, arg = `WHERE ps.map_name = ?`, mapName
	case campaignID > 0:
		filter, arg = `JOIN campaign_maps cm ON ps.map_id = cm.id
		WHERE cm.campaign_id = ?`, campaignID
	default:
		return s.rankings(ctx)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+summedSessionPlayerColumns+`
		FROM player_sessions ps
		`+filter+`
		GROUP BY ps.steam_id
		ORDER BY points DESC, ps.steam_id ASC
		LIMIT 100`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRankedPlayers(rows)
}
