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
	statsPrefix  = "[L4D2STATS/1]"
	queueSize    = 2048
	batchSize    = 128
	steam64Base  = 76561197960265728
	maxAccountID = 1<<32 - 1
)

type statEvent struct {
	id                                                uint64
	name                                              string
	points, common, special, headshot, revive, finale int
}

func parseStat(line string) (statEvent, bool) {
	var event statEvent
	rest, ok := strings.CutPrefix(line, statsPrefix+" ")
	if !ok {
		return event, false
	}
	kind, rest, _ := strings.Cut(rest, " ")
	id, rest, _ := strings.Cut(rest, " ")
	name, flag, _ := strings.Cut(rest, " ")
	if (flag != "0" && flag != "1") || len(id) != 17 || id[0] != '7' {
		return event, false
	}
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil || n <= steam64Base || n > steam64Base+maxAccountID {
		return event, false
	}
	event.id = n
	if name != "-" {
		var decoded [128]byte
		if len(name) == 0 || len(name) > 2*len(decoded) {
			return event, false
		}
		size, err := hex.Decode(decoded[:], []byte(name))
		if err != nil || !utf8.Valid(decoded[:size]) || bytes.IndexByte(decoded[:size], 0) >= 0 {
			return event, false
		}
		event.name = string(decoded[:size])
	}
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

type statsStore struct {
	db      *sql.DB
	queue   chan statEvent
	done    chan struct{}
	mu      sync.Mutex
	closed  bool
	dropped atomic.Uint64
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
	store := &statsStore{db: db, queue: make(chan statEvent, queueSize), done: make(chan struct{})}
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

func (s *statsStore) offer(line string) {
	if event, ok := parseStat(line); ok {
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
