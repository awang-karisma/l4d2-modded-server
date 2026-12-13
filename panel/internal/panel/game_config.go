package panel

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

type configRowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type configQuerier interface {
	configRowQuerier
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}
type gameConfigEntry struct {
	key, env, fallback string
	runtime            bool
}

var gameConfigRegistry = []gameConfigEntry{
	{"start_map", "START_MAP", "c2m1_highway", false}, {"gamemode", "GAMEMODE", "coop", false},
	{"maxplayers", "MAXPLAYERS", "8", false}, {"tickrate", "TICKRATE", "", false},
	{"sv_lan", "SV_LAN", "", false}, {"extra_args", "EXTRA_ARGS", "", false},
	{"hostname", "L4D2_HOSTNAME", "Left 4 Dead 2 Modded Server", true},
	{"sv_region", "SV_REGION", "255", true}, {"z_difficulty", "Z_DIFFICULTY", "Normal", true},
	{"sv_steamgroup", "SV_STEAMGROUP", "", true}, {"sv_steamgroup_exclusive", "SV_STEAMGROUP_EXCLUSIVE", "", true},
	{"sv_gametypes", "SV_GAMETYPES", "", true}, {"sv_password", "SV_PASSWORD", "", true},
	{"sv_consistency", "SV_CONSISTENCY", "0", true}, {"sv_allow_lobby_connect_only", "SV_ALLOW_LOBBY_CONNECT_ONLY", "0", true},
	{"sv_cheats", "SV_CHEATS", "0", true}, {"sv_alltalk", "SV_ALLTALK", "0", true},
	{"sv_voiceenable", "SV_VOICEENABLE", "1", true}, {"sv_logbans", "SV_LOGBANS", "1", true},
	{"sv_logecho", "SV_LOGECHO", "1", true}, {"sv_logfile", "SV_LOGFILE", "1", true}, {"sv_log_onefile", "SV_LOG_ONEFILE", "0", true},
}

type gameConfigSnapshot struct {
	Values  map[string]string `json:"values"`
	Sources map[string]string `json:"sources"`
	Issues  map[string]string `json:"issues"`
}

var errInvalidConfigKey = errors.New("invalid game configuration key")
var errSetupRequired = errors.New("complete game setup first")

func gameEntry(key string) (gameConfigEntry, bool) {
	for _, e := range gameConfigRegistry {
		if e.key == key {
			return e, true
		}
	}
	return gameConfigEntry{}, false
}
func configIssue(e gameConfigEntry, v string) string {
	if e.runtime {
		if !validConfigValue(v) {
			return "must be valid UTF-8, at most 127 bytes, without control characters"
		}
		return ""
	}
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return "must be valid UTF-8 without NUL"
	}
	switch e.key {
	case "start_map", "gamemode":
		if v == "" {
			if e.key == "start_map" {
				return "must not be empty"
			}
			return ""
		}
		if strings.HasPrefix(v, "+") || strings.HasPrefix(v, "-") || strings.IndexFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return "must be a single token without a leading sign"
		}
	case "maxplayers", "tickrate":
		if v == "" && e.key == "tickrate" {
			return ""
		}
		nonzero := false
		for _, c := range v {
			if c < '0' || c > '9' {
				return "must be a positive decimal integer"
			}
			if c != '0' {
				nonzero = true
			}
		}
		if !nonzero {
			return "must be a positive decimal integer"
		}
	case "sv_lan":
		switch strings.ToLower(v) {
		case "", "0", "1", "false", "true":
		default:
			return "must be empty, 0, 1, false or true"
		}
	case "extra_args":
		if len(v) > 4096 {
			return "must be at most 4096 bytes"
		}
		if _, err := parseExtraArgs(v); err != nil {
			return "invalid argument quoting or shell operator"
		}
	}
	return ""
}
func resolveGameConfig(ctx context.Context, db configQuerier, patch map[string]*string) (gameConfigSnapshot, error) {
	cfg := gameConfigSnapshot{Values: map[string]string{}, Sources: map[string]string{}, Issues: map[string]string{}}
	rows, err := db.QueryContext(ctx, `SELECT key,value FROM game_config_overrides`)
	if err != nil {
		return cfg, err
	}
	overrides := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			rows.Close()
			return cfg, err
		}
		overrides[key] = value
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return cfg, err
	}
	if err = rows.Close(); err != nil {
		return cfg, err
	}
	for key, value := range patch {
		if _, ok := gameEntry(key); !ok {
			return cfg, errInvalidConfigKey
		}
		if value == nil {
			delete(overrides, key)
		} else {
			overrides[key] = *value
		}
	}
	for _, e := range gameConfigRegistry {
		value, ok := overrides[e.key]
		source := "database"
		if !ok {
			value, ok = os.LookupEnv(e.env)
			source = "environment"
			if e.key == "hostname" {
				if marker, present := os.LookupEnv("L4D2_HOSTNAME_FORWARDED"); present && marker == "" {
					ok = false
				}
			}
		}
		if !ok {
			value = e.fallback
			source = "default"
		}
		cfg.Values[e.key], cfg.Sources[e.key] = value, source
		if issue := configIssue(e, value); issue != "" {
			cfg.Issues[e.key] = issue
		}
	}
	return cfg, nil
}
func applyGameConfigPatch(ctx context.Context, tx *sql.Tx, values map[string]*string) error {
	for key, value := range values {
		if _, ok := gameEntry(key); !ok {
			return errInvalidConfigKey
		}
		var err error
		if value == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM game_config_overrides WHERE key=?`, key)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO game_config_overrides(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, *value)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
func gameSetupComplete(ctx context.Context, db configQuerier) (bool, error) {
	var id int
	err := db.QueryRowContext(ctx, `SELECT id FROM game_setup WHERE id=1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
