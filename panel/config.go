package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const configPrefix = "[L4D2CFG/1]"

var configDefaults = map[string]string{
	"sv_consistency": "0", "sv_pure": "0", "sv_allow_lobby_connect_only": "0",
	"sv_cheats": "0", "sv_alltalk": "0", "sv_voiceenable": "1",
	"sv_logbans": "1", "sv_logecho": "1", "sv_logfile": "1", "sv_log_onefile": "0",
}
var configEnv = map[string]string{
	"hostname": "HOSTNAME", "sv_region": "SV_REGION", "sv_steamgroup": "SV_STEAMGROUP",
	"sv_steamgroup_exclusive": "SV_STEAMGROUP_EXCLUSIVE", "z_difficulty": "Z_DIFFICULTY", "sv_gametypes": "SV_GAMETYPES",
	"sv_consistency": "SV_CONSISTENCY", "sv_pure": "SV_PURE", "sv_allow_lobby_connect_only": "SV_ALLOW_LOBBY_CONNECT_ONLY",
	"sv_cheats": "SV_CHEATS", "sv_alltalk": "SV_ALLTALK", "sv_voiceenable": "SV_VOICEENABLE", "sv_logbans": "SV_LOGBANS",
	"sv_logecho": "SV_LOGECHO", "sv_logfile": "SV_LOGFILE", "sv_log_onefile": "SV_LOG_ONEFILE",
}
var configAllowed = map[string]bool{
	"hostname": true, "sv_region": true, "sv_steamgroup": true, "sv_steamgroup_exclusive": true,
	"z_difficulty": true, "sv_gametypes": true, "sv_consistency": true, "sv_pure": true,
	"sv_allow_lobby_connect_only": true, "sv_cheats": true, "sv_alltalk": true, "sv_voiceenable": true,
	"sv_logbans": true, "sv_logecho": true, "sv_logfile": true, "sv_log_onefile": true,
}

func validConfigValue(v string) bool {
	if len(v) > 127 || !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func initConfig(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS desired_config (name TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS config_metadata (key TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	var initialized int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM config_metadata WHERE key='seeded'`).Scan(&initialized); err != nil {
		return err
	}
	if initialized != 0 {
		return tx.Commit()
	}
	for name, value := range configDefaults {
		if key := configEnv[name]; key != "" {
			if v, ok := os.LookupEnv(key); ok {
				value = v
			}
		}
		if !validConfigValue(value) {
			return fmt.Errorf("invalid configuration seed for %s", name)
		}
		if _, err = tx.Exec(`INSERT OR IGNORE INTO desired_config(name,value) VALUES(?,?)`, name, value); err != nil {
			return err
		}
	}
	for name, key := range configEnv {
		if _, exists := configDefaults[name]; exists {
			continue
		}
		if value, ok := os.LookupEnv(key); ok {
			if !validConfigValue(value) {
				return fmt.Errorf("invalid configuration seed for %s", name)
			}
			if _, err = tx.Exec(`INSERT OR IGNORE INTO desired_config(name,value) VALUES(?,?)`, name, value); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec(`INSERT INTO config_metadata(key) VALUES('seeded')`); err != nil {
		return err
	}
	return tx.Commit()
}
func configValues(db *sql.DB) (map[string]string, error) {
	rows, err := db.Query(`SELECT name,value FROM desired_config`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]string{}
	for rows.Next() {
		var n, v string
		if err = rows.Scan(&n, &v); err != nil {
			return nil, err
		}
		if configAllowed[n] {
			values[n] = v
		}
	}
	return values, rows.Err()
}
func saveConfig(db *sql.DB, values map[string]string) error {
	for n, v := range values {
		if !configAllowed[n] || !validConfigValue(v) {
			return fmt.Errorf("invalid configuration value or name: %s", n)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for n, v := range values {
		if _, err = tx.Exec(`INSERT INTO desired_config(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`, n, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type configReply struct{ name, status, value string }
type configBridge struct {
	mu        sync.Mutex
	op        sync.Mutex
	pending   map[string]chan configReply
	ready     bool
	applying  int
	live      map[string]string
	lastError string
}

func (b *configBridge) receive(line string, s *supervisor, child *gameProcess) {
	if line == configPrefix+" ready" {
		b.mu.Lock()
		b.ready = true
		b.applying++
		b.live = nil
		b.lastError = ""
		b.mu.Unlock()
		go s.applyConfig(child)
		return
	}
	f := strings.Fields(line)
	if len(f) != 5 || f[0] != configPrefix || len(f[1]) != 32 {
		return
	}
	if _, err := hex.DecodeString(f[1]); err != nil || strings.ToLower(f[1]) != f[1] {
		return
	}
	if !configAllowed[f[2]] && f[2] != "rcon_password" && f[2] != "sv_password" {
		return
	}
	if f[3] != "ok" && f[3] != "missing" && f[3] != "denied" && f[3] != "invalid" {
		return
	}
	value := ""
	if f[4] != "-" {
		raw, err := hex.DecodeString(f[4])
		if err != nil || !validConfigValue(string(raw)) {
			return
		}
		value = string(raw)
	}
	b.mu.Lock()
	ch := b.pending[f[1]]
	b.mu.Unlock()
	if ch != nil {
		select {
		case ch <- configReply{f[2], f[3], value}:
		default:
		}
	}
}
func (s *supervisor) configCommand(child *gameProcess, action, name, value string) (string, error) {
	b := child.bridge
	b.mu.Lock()
	ready := b.ready
	b.mu.Unlock()
	if !ready {
		return "", errors.New("configuration bridge unavailable or not ready")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	nonce := hex.EncodeToString(raw[:])
	ch := make(chan configReply, 1)
	b.mu.Lock()
	if b.pending == nil {
		b.pending = map[string]chan configReply{}
	}
	b.pending[nonce] = ch
	b.mu.Unlock()
	defer func() { b.mu.Lock(); delete(b.pending, nonce); b.mu.Unlock() }()
	encoded := hex.EncodeToString([]byte(value))
	if encoded == "" {
		encoded = "-"
	}
	command := "sm_panel_config " + nonce + " " + action + " " + name
	if action == "set" {
		command += " " + encoded
	}
	s.mu.Lock()
	if s.child != child || s.state != "running" {
		s.mu.Unlock()
		return "", errNotRunning
	}
	err := child.write(command)
	s.mu.Unlock()
	if err != nil {
		return "", errors.New("could not send configuration command")
	}
	timer := time.NewTimer(1200 * time.Millisecond)
	defer timer.Stop()
	select {
	case reply := <-ch:
		if reply.name != name {
			return "", errors.New("invalid bridge response")
		}
		if reply.status != "ok" {
			return "", fmt.Errorf("%s: %s", name, reply.status)
		}
		return reply.value, nil
	case <-child.done:
		return "", errNotRunning
	case <-timer.C:
		return "", fmt.Errorf("%s: configuration bridge timed out", name)
	}
}
func (s *supervisor) applyConfig(child *gameProcess) {
	b := child.bridge
	b.op.Lock()
	defer b.op.Unlock()
	values, err := configValues(s.stats.db)
	if err == nil {
		err = s.pushValues(child, values)
	}
	for name, key := range map[string]string{"rcon_password": "RCON_PASSWORD", "sv_password": "SV_PASSWORD"} {
		if value, ok := os.LookupEnv(key); ok {
			if !validConfigValue(value) {
				if err == nil {
					err = fmt.Errorf("invalid %s environment value", key)
				}
				continue
			}
			if _, e := s.configCommand(child, "set", name, value); e != nil && err == nil {
				err = e
			}
		}
	}
	b.mu.Lock()
	b.applying--
	if err != nil {
		b.lastError = err.Error()
	} else {
		b.lastError = ""
	}
	b.mu.Unlock()
}
func (s *supervisor) pushValues(child *gameProcess, values map[string]string) error {
	var failures []string
	for name, value := range values {
		actual, err := s.configCommand(child, "set", name, value)
		if err != nil {
			failures = append(failures, err.Error())
			if errors.Is(err, errNotRunning) || strings.Contains(err.Error(), "timed out") {
				break
			}
			continue
		}
		child.bridge.mu.Lock()
		if child.bridge.live == nil {
			child.bridge.live = map[string]string{}
		}
		child.bridge.live[name] = actual
		child.bridge.mu.Unlock()
		if actual != value {
			failures = append(failures, name+": readback differs from desired value")
		}
	}
	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}
func (p *panel) configStatus(w http.ResponseWriter, r *http.Request) {
	values, err := configValues(p.stats.db)
	if err != nil {
		writeError(w, 500, "could not load configuration")
		return
	}
	status, child := p.game.status()
	bridge := "offline"
	message := ""
	live := map[string]string{}
	if child != nil && status.State == "running" {
		bridge = "waiting"
		if strings.EqualFold(os.Getenv("INSTALL_SOURCEMOD"), "false") || time.Since(child.started) > 15*time.Second {
			bridge = "unavailable"
		}
		child.bridge.mu.Lock()
		if child.bridge.ready {
			bridge = "ready"
			if child.bridge.applying > 0 {
				bridge = "waiting"
			}
		}
		if child.bridge.lastError != "" {
			bridge = "error"
			message = child.bridge.lastError
		}
		for n, v := range child.bridge.live {
			live[n] = v
		}
		child.bridge.mu.Unlock()
	}
	writeJSON(w, 200, struct {
		Values map[string]string `json:"values"`
		Live   map[string]string `json:"live"`
		Bridge string            `json:"bridge"`
		Error  string            `json:"error"`
	}{values, live, bridge, message})
}
func (p *panel) configSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Values map[string]string `json:"values"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Values == nil {
		writeError(w, 400, "values required")
		return
	}
	for n, v := range body.Values {
		if !configAllowed[n] || !validConfigValue(v) {
			writeError(w, 400, "invalid configuration name or value")
			return
		}
	}
	if err := saveConfig(p.stats.db, body.Values); err != nil {
		writeError(w, 500, "could not save configuration")
		return
	}
	p.configStatus(w, r)
}
func (p *panel) configAction(pull bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct{}
		if !decodeBody(w, r, &body) {
			return
		}
		_, child := p.game.status()
		if child == nil {
			writeError(w, 409, "game server is offline")
			return
		}
		b := child.bridge
		b.op.Lock()
		defer b.op.Unlock()
		values, err := configValues(p.stats.db)
		if err == nil && pull {
			result := map[string]string{}
			for name := range values {
				var v string
				v, err = p.game.configCommand(child, "get", name, "")
				if err != nil {
					break
				}
				result[name] = v
			}
			if err == nil {
				p.game.mu.Lock()
				if p.game.child != child || p.game.state != "running" {
					err = errNotRunning
				} else {
					err = saveConfig(p.stats.db, result)
				}
				p.game.mu.Unlock()
				if err == nil {
					b.mu.Lock()
					b.live = result
					b.mu.Unlock()
				}
			}
		} else if err == nil {
			err = p.game.pushValues(child, values)
		}
		b.mu.Lock()
		if err != nil {
			b.lastError = err.Error()
		} else {
			b.lastError = ""
		}
		b.mu.Unlock()
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
		p.configStatus(w, r)
	}
}
