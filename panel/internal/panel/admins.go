package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func formatSteam2(accountID uint64) string {
	return fmt.Sprintf("STEAM_1:%d:%d", accountID&1, accountID>>1)
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func parseSteamIdentity(raw string) (steam2, steam64 string, ok bool) {
	if hasControlChar(raw) {
		return "", "", false
	}
	s := strings.Trim(raw, " ")
	if s == "" {
		return "", "", false
	}
	if len(s) == 17 && s[0] == '7' && isASCIIDigits(s) {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil || n <= steam64Base || n > steam64Base+maxAccountID {
			return "", "", false
		}
		accountID := n - steam64Base
		return formatSteam2(accountID), strconv.FormatUint(n, 10), true
	}
	if rest, hasPrefix := strings.CutPrefix(s, "STEAM_0:"); hasPrefix {
		return parseSteam2Parts(rest)
	}
	if rest, hasPrefix := strings.CutPrefix(s, "STEAM_1:"); hasPrefix {
		return parseSteam2Parts(rest)
	}
	inner := s
	if strings.HasPrefix(s, "[") {
		if !strings.HasSuffix(s, "]") {
			return "", "", false
		}
		inner = s[1 : len(s)-1]
	} else if strings.HasSuffix(s, "]") {
		return "", "", false
	}
	if acctStr, hasPrefix := strings.CutPrefix(inner, "U:1:"); hasPrefix && isASCIIDigits(acctStr) {
		acct, err := strconv.ParseUint(acctStr, 10, 64)
		if err != nil || acct == 0 || acct > maxAccountID {
			return "", "", false
		}
		return formatSteam2(acct), strconv.FormatUint(steam64Base+acct, 10), true
	}
	return "", "", false
}

func parseSteam2Parts(rest string) (steam2, steam64 string, ok bool) {
	yStr, zStr, hasColon := strings.Cut(rest, ":")
	if !hasColon || (yStr != "0" && yStr != "1") || !isASCIIDigits(zStr) {
		return "", "", false
	}
	z, err := strconv.ParseUint(zStr, 10, 64)
	if err != nil {
		return "", "", false
	}
	y := uint64(yStr[0] - '0')
	if z > (maxAccountID-y)/2 {
		return "", "", false
	}
	accountID := z*2 + y
	if accountID == 0 {
		return "", "", false
	}
	return formatSteam2(accountID), strconv.FormatUint(steam64Base+accountID, 10), true
}

func validAdminFlags(raw string) (string, bool) {
	if hasControlChar(raw) {
		return "", false
	}
	s := strings.Trim(raw, " ")
	if len(s) == 0 || len(s) > 32 {
		return "", false
	}
	flagsPart := s
	if imm, rest, hasColon := strings.Cut(s, ":"); hasColon {
		if len(imm) < 1 || len(imm) > 2 || !isASCIIDigits(imm) {
			return "", false
		}
		flagsPart = rest
	}
	if len(flagsPart) == 0 {
		return "", false
	}
	for i := range len(flagsPart) {
		b := flagsPart[i]
		if !((b >= 'a' && b <= 't') || b == 'z') {
			return "", false
		}
	}
	return s, true
}

func sanitizeAdminName(raw string) string {
	valid := strings.ToValidUTF8(strings.TrimSpace(raw), "")
	var b strings.Builder
	b.Grow(min(len(valid), 128))
	for _, r := range valid {
		if unicode.IsControl(r) {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > 128 {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

type panelAdmin struct {
	Steam2    string `json:"steam2"`
	SteamID   string `json:"steam_id"`
	Name      string `json:"name"`
	Flags     string `json:"flags"`
	UpdatedAt int64  `json:"updated_at"`
}

func listPanelAdmins(db *sql.DB) ([]panelAdmin, error) {
	rows, err := db.Query(`SELECT steam2, steam_id, name, flags, updated_at FROM sm_admins ORDER BY updated_at DESC, steam2 ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	admins := make([]panelAdmin, 0)
	for rows.Next() {
		var adm panelAdmin
		if err := rows.Scan(&adm.Steam2, &adm.SteamID, &adm.Name, &adm.Flags, &adm.UpdatedAt); err != nil {
			return nil, err
		}
		admins = append(admins, adm)
	}
	return admins, rows.Err()
}

func upsertPanelAdmin(db *sql.DB, adm panelAdmin) error {
	_, err := db.Exec(`INSERT INTO sm_admins (steam2, steam_id, name, flags, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(steam2) DO UPDATE SET
		steam_id = excluded.steam_id,
		name = coalesce(nullif(excluded.name, ''), sm_admins.name),
		flags = excluded.flags,
		updated_at = excluded.updated_at`,
		adm.Steam2, adm.SteamID, adm.Name, adm.Flags, adm.UpdatedAt)
	return err
}

func removePanelAdmin(db *sql.DB, steam2 string) (bool, error) {
	res, err := db.Exec(`DELETE FROM sm_admins WHERE steam2 = ?`, steam2)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

type adminEntry struct {
	Steam2    string `json:"steam2"`
	SteamID   string `json:"steam_id"`
	Name      string `json:"name"`
	Flags     string `json:"flags"`
	Source    string `json:"source"`
	Editable  bool   `json:"editable"`
	UpdatedAt int64  `json:"updated_at"`
}

type adminsStatusResponse struct {
	Admins              []adminEntry    `json:"admins"`
	Online              []PlayerInfo    `json:"online"`
	History             []historyPlayer `json:"history"`
	PlayersAvailable    bool            `json:"players_available"`
	ServerRunning       bool            `json:"server_running"`
	HasTemplateOverride bool            `json:"has_template_override"`
}

type adminsMutateResponse struct {
	adminsStatusResponse
	AppliedLive bool   `json:"applied_live"`
	Message     string `json:"message"`
}

func parseAdminsFile(body string) []adminEntry {
	var entries []adminEntry
	for line := range strings.SplitAfterSeq(body, "\n") {
		clean := strings.TrimSpace(line)
		if clean == "" || strings.HasPrefix(clean, "//") {
			continue
		}
		if strings.HasSuffix(clean, adminMarker) || strings.HasSuffix(clean, panelAdminMarker) {
			continue
		}
		var id, flags string
		if head, ok := strings.CutPrefix(clean, `"`); ok {
			var rest string
			var found bool
			id, rest, found = strings.Cut(head, `"`)
			if !found {
				continue
			}
			rest = strings.TrimSpace(rest)
			if qRest, qOK := strings.CutPrefix(rest, `"`); qOK {
				flags, _, _ = strings.Cut(qRest, `"`)
			} else {
				flags, _, _ = strings.Cut(rest, " ")
				flags, _, _ = strings.Cut(flags, "\t")
			}
		} else {
			fields := strings.Fields(clean)
			if len(fields) == 0 {
				continue
			}
			id = fields[0]
			if len(fields) > 1 {
				flags = fields[1]
			}
		}
		if id == "" {
			continue
		}
		entry := adminEntry{
			Steam2:   id,
			Flags:    flags,
			Source:   "file",
			Editable: false,
		}
		if s2, s64, ok := parseSteamIdentity(id); ok {
			entry.Steam2 = s2
			entry.SteamID = s64
		}
		entries = append(entries, entry)
	}
	return entries
}

func readManualAdmins(configDir, gameDir string) ([]adminEntry, bool, error) {
	if configDir != "" {
		configRoot, err := optionalRoot(configDir)
		if err != nil {
			return nil, false, err
		}
		if configRoot != nil {
			defer configRoot.Close()
			info, err := optionalRegular(configRoot, "admins_simple.ini")
			if err != nil {
				return nil, false, err
			}
			if info != nil {
				body, err := configRoot.ReadFile("admins_simple.ini")
				if err != nil {
					return nil, false, err
				}
				entries := parseAdminsFile(string(body))
				return entries, len(entries) > 0, nil
			}
		}
	}
	if gameDir != "" {
		gameRoot, err := optionalRoot(gameDir)
		if err != nil {
			return nil, false, err
		}
		if gameRoot != nil {
			defer gameRoot.Close()
			dest := filepath.Join("addons/sourcemod/configs", "admins_simple.ini")
			info, err := optionalRegular(gameRoot, dest)
			if err != nil {
				return nil, false, err
			}
			if info != nil {
				body, err := gameRoot.ReadFile(dest)
				if err != nil {
					return nil, false, err
				}
				return parseAdminsFile(string(body)), false, nil
			}
		}
	}
	return nil, false, nil
}

func (p *panel) resolvedDirs() (configDir, gameDir string) {
	gameDir = p.gameDir
	if p.game != nil {
		configDir = p.game.launch.configDir
		if gameDir == "" {
			gameDir = p.game.launch.gameDir
		}
	}
	return configDir, gameDir
}

func (p *panel) syncAdminsLive() (bool, error) {
	configDir, gameDir := p.resolvedDirs()
	if gameDir == "" {
		return false, nil
	}
	game, err := optionalRoot(gameDir)
	if err != nil || game == nil {
		return false, err
	}
	defer game.Close()
	const configsDir = "addons/sourcemod/configs"
	exists, err := optionalDir(game, configsDir)
	if err != nil || !exists {
		return false, err
	}
	var config *os.Root
	if configDir != "" {
		config, err = optionalRoot(configDir)
		if err != nil {
			return false, err
		}
		if config != nil {
			defer config.Close()
		}
	}
	admins, err := listPanelAdmins(p.stats.db)
	if err != nil {
		return false, err
	}
	err = syncAdmins(config, game, configsDir, admins...)
	return err == nil, err
}

func (p *panel) buildAdminsStatus(ctx context.Context) (adminsStatusResponse, error) {
	resp := adminsStatusResponse{
		Admins:  []adminEntry{},
		Online:  []PlayerInfo{},
		History: []historyPlayer{},
	}
	history, err := p.stats.playerHistory(ctx)
	if err != nil {
		return resp, err
	}
	if history != nil {
		resp.History = history
	}

	if p.game != nil {
		status, _ := p.game.status()
		resp.ServerRunning = status.State == "running"
		if resp.ServerRunning {
			players, err := p.game.getPlayersTimeout(1500 * time.Millisecond)
			if err == nil {
				resp.PlayersAvailable = true
				for _, pl := range players {
					if !pl.Bot {
						resp.Online = append(resp.Online, pl)
					}
				}
			}
		}
	}

	configDir, gameDir := p.resolvedDirs()
	fileEntries, hasTemplateOverride, err := readManualAdmins(configDir, gameDir)
	if err != nil {
		return resp, err
	}
	resp.HasTemplateOverride = hasTemplateOverride

	seen := make(map[string]bool)
	dedupedFile := make([]adminEntry, 0, len(fileEntries))
	for _, entry := range fileEntries {
		if isAdminSeen(seen, entry.Steam2) {
			continue
		}
		markAdminSeen(seen, entry.Steam2)
		dedupedFile = append(dedupedFile, entry)
	}

	panelEntries, err := listPanelAdmins(p.stats.db)
	if err != nil {
		return resp, err
	}
	for _, adm := range panelEntries {
		if isAdminSeen(seen, adm.Steam2) {
			continue
		}
		markAdminSeen(seen, adm.Steam2)
		resp.Admins = append(resp.Admins, adminEntry{
			Steam2:    adm.Steam2,
			SteamID:   adm.SteamID,
			Name:      adm.Name,
			Flags:     adm.Flags,
			Source:    "panel",
			Editable:  true,
			UpdatedAt: adm.UpdatedAt,
		})
	}
	resp.Admins = append(resp.Admins, dedupedFile...)

	for _, raw := range strings.FieldsFunc(os.Getenv("SM_ADMINS"), func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		id := cvarSanitizer.Replace(raw)
		if id == "" || isAdminSeen(seen, id) {
			continue
		}
		entry := adminEntry{
			Steam2:   id,
			Flags:    "99:z",
			Source:   "env",
			Editable: false,
		}
		if s2, s64, ok := parseSteamIdentity(id); ok {
			entry.Steam2 = s2
			entry.SteamID = s64
		}
		markAdminSeen(seen, id)
		resp.Admins = append(resp.Admins, entry)
	}

	knownNames := make(map[string]string, len(resp.History)+len(resp.Online))
	for _, hp := range resp.History {
		if hp.Name == "" {
			continue
		}
		if hp.Steam2 != "" {
			knownNames[hp.Steam2] = hp.Name
		}
		if hp.SteamID != "" {
			knownNames[hp.SteamID] = hp.Name
		}
	}
	for _, op := range resp.Online {
		if op.Name == "" {
			continue
		}
		if op.Steam2 != "" {
			knownNames[op.Steam2] = op.Name
		}
		if op.SteamID != "" {
			knownNames[op.SteamID] = op.Name
		}
	}
	for i := range resp.Admins {
		if resp.Admins[i].Name != "" {
			continue
		}
		if name := knownNames[resp.Admins[i].Steam2]; name != "" {
			resp.Admins[i].Name = name
		} else if name := knownNames[resp.Admins[i].SteamID]; name != "" {
			resp.Admins[i].Name = name
		}
	}

	return resp, nil
}

func (p *panel) adminsStatus(w http.ResponseWriter, r *http.Request) {
	if p.stats == nil {
		writeError(w, http.StatusServiceUnavailable, "rankings database is not available")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	status, err := p.buildAdminsStatus(ctx)
	if err != nil {
		log.Printf("load admins: %v", err)
		writeError(w, http.StatusInternalServerError, "could not load admins")
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (p *panel) adminsMutate(w http.ResponseWriter, r *http.Request) {
	if p.stats == nil {
		writeError(w, http.StatusServiceUnavailable, "rankings database is not available")
		return
	}
	var body struct {
		Action   string `json:"action"`
		Identity string `json:"identity"`
		Name     string `json:"name"`
		Flags    string `json:"flags"`
	}
	if !decodeBody(w, r, &body) {
		return
	}

	var verb string
	switch body.Action {
	case "upsert":
		steam2, steam64, ok := parseSteamIdentity(body.Identity)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid Steam identity")
			return
		}
		flags := "99:z"
		if strings.TrimSpace(body.Flags) != "" {
			var valid bool
			flags, valid = validAdminFlags(body.Flags)
			if !valid {
				writeError(w, http.StatusBadRequest, "invalid SourceMod admin flags")
				return
			}
		}
		configDir, gameDir := p.resolvedDirs()
		fileEntries, _, err := readManualAdmins(configDir, gameDir)
		if err != nil {
			log.Printf("read manual admins: %v", err)
			writeError(w, http.StatusInternalServerError, "could not check admins_simple.ini")
			return
		}
		fileSeen := make(map[string]bool, len(fileEntries))
		for _, entry := range fileEntries {
			markAdminSeen(fileSeen, entry.Steam2)
		}
		if isAdminSeen(fileSeen, steam2) {
			writeError(w, http.StatusConflict, "this SteamID is overridden by admins_simple.ini")
			return
		}
		name := sanitizeAdminName(body.Name)
		if err := upsertPanelAdmin(p.stats.db, panelAdmin{
			Steam2:    steam2,
			SteamID:   steam64,
			Name:      name,
			Flags:     flags,
			UpdatedAt: time.Now().Unix(),
		}); err != nil {
			log.Printf("save admin: %v", err)
			writeError(w, http.StatusInternalServerError, "could not save admin")
			return
		}
		verb = "Saved"
	case "remove":
		steam2, _, ok := parseSteamIdentity(body.Identity)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid Steam identity")
			return
		}
		if _, err := removePanelAdmin(p.stats.db, steam2); err != nil {
			log.Printf("remove admin: %v", err)
			writeError(w, http.StatusInternalServerError, "could not remove admin")
			return
		}
		verb = "Removed"
	default:
		writeError(w, http.StatusBadRequest, "action must be upsert or remove")
		return
	}

	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()

	synced, err := p.syncAdminsLive()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("sync admins_simple.ini: %v", err)
		writeError(w, http.StatusInternalServerError, "could not update admins_simple.ini")
		return
	}

	appliedLive := false
	if synced && p.game != nil {
		appliedLive = p.game.reloadAdmins()
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	status, err := p.buildAdminsStatus(ctx)
	if err != nil {
		log.Printf("load admins after mutation: %v", err)
		writeError(w, http.StatusInternalServerError, "admin saved, but could not reload admin status")
		return
	}

	message := verb + " admin (will apply on next server start)."
	if appliedLive {
		message = verb + " admin and reloaded SourceMod admins live."
	}
	writeJSON(w, http.StatusOK, adminsMutateResponse{
		adminsStatusResponse: status,
		AppliedLive:          appliedLive,
		Message:              message,
	})
}
