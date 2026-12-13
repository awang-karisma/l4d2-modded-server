package panel

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"l4d2panel/internal/steamid"
)

const (
	cmdPrefix = "[L4D2CMD/1]"
	plyPrefix = "[L4D2PLY/1]"
)

type CommandParam struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"` // "player", "player_multi", "number", "enum", "color", "text"
	Required    bool     `json:"required"`
	Label       string   `json:"label"`
	Options     []string `json:"options,omitempty"`
	Default     any      `json:"default,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Step        *float64 `json:"step,omitempty"`
	Description string   `json:"description,omitempty"`
}

type CommandInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Plugin      string         `json:"plugin"`
	AdminFlags  int            `json:"admin_flags"`
	FlagLetters string         `json:"flag_letters"`
	Params      []CommandParam `json:"params"`
	Category    string         `json:"category,omitempty"`
}

type PlayerInfo struct {
	UserID    int    `json:"userid"`
	Name      string `json:"name"`
	Team      int    `json:"team"`
	TeamName  string `json:"team_name,omitempty"`
	Alive     bool   `json:"alive"`
	Health    int    `json:"health"`
	Bot       bool   `json:"bot"`
	SteamID   string `json:"steam_id,omitempty"`
	Steam2    string `json:"steam2,omitempty"`
	Ping      int    `json:"ping,omitempty"`
	Loss      int    `json:"loss,omitempty"`
	Connected string `json:"connected,omitempty"`
	State     string `json:"state,omitempty"`
}

// pendingRequest collects the items of one nonce-tagged bridge listing.
type pendingRequest[T any] struct {
	items    []T
	doneChan chan struct{}
}

type commandsBridge struct {
	mu         sync.Mutex
	timeout    time.Duration
	pendingCmd map[string]*pendingRequest[CommandInfo]
	pendingPly map[string]*pendingRequest[PlayerInfo]
}

func newNonce() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func newCommandsBridge() *commandsBridge {
	return &commandsBridge{
		timeout:    5 * time.Second,
		pendingCmd: make(map[string]*pendingRequest[CommandInfo]),
		pendingPly: make(map[string]*pendingRequest[PlayerInfo]),
	}
}

// decodeHexField decodes a hex-encoded bridge field. "-" and invalid hex both
// decode to the empty string.
func decodeHexField(field string) string {
	if field == "-" {
		return ""
	}
	raw, err := hex.DecodeString(field)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (b *commandsBridge) receive(line string) {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return
	}
	switch fields[0] {
	case cmdPrefix:
		receiveBridgeFrame(b, b.pendingCmd, fields, 7, parseCommandItem)
	case plyPrefix:
		receiveBridgeFrame(b, b.pendingPly, fields, 9, parsePlayerItem)
	}
}

// receiveBridgeFrame applies one "<prefix> <nonce> <action> ..." frame to the
// matching pending request. Unknown nonces and actions are ignored.
func receiveBridgeFrame[T any](b *commandsBridge, pending map[string]*pendingRequest[T], fields []string, minItemFields int, parse func([]string) T) {
	nonce, action := fields[1], fields[2]
	b.mu.Lock()
	req := pending[nonce]
	b.mu.Unlock()
	if req == nil {
		return
	}
	switch action {
	case "item":
		if len(fields) < minItemFields {
			return
		}
		item := parse(fields)
		b.mu.Lock()
		req.items = append(req.items, item)
		b.mu.Unlock()
	case "done":
		b.mu.Lock()
		delete(pending, nonce)
		b.mu.Unlock()
		select {
		case <-req.doneChan:
		default:
			close(req.doneChan)
		}
	}
}

func parseCommandItem(fields []string) CommandInfo {
	name := fields[3]
	adminFlags, _ := strconv.Atoi(fields[4])
	var flagLetters, hexDesc, hexPlugin string
	if len(fields) >= 8 {
		flagLetters = fields[5]
		if flagLetters == "-" {
			flagLetters = ""
		}
		hexDesc, hexPlugin = fields[6], fields[7]
	} else {
		hexDesc, hexPlugin = fields[5], fields[6]
	}
	desc := decodeHexField(hexDesc)
	params := inferCommandParams(name, desc)
	if params == nil {
		params = []CommandParam{}
	}
	return CommandInfo{
		Name:        name,
		Description: desc,
		Plugin:      decodeHexField(hexPlugin),
		AdminFlags:  adminFlags,
		FlagLetters: flagLetters,
		Category:    categorizeCommand(name, desc),
		Params:      params,
	}
}

func parsePlayerItem(fields []string) PlayerInfo {
	userid, _ := strconv.Atoi(fields[3])
	team, _ := strconv.Atoi(fields[4])
	alive, _ := strconv.Atoi(fields[5])
	health, _ := strconv.Atoi(fields[6])
	bot, _ := strconv.Atoi(fields[7])
	teamName := ""
	switch team {
	case 1:
		teamName = "Spectator"
	case 2:
		teamName = "Survivor"
	case 3:
		teamName = "Infected"
	}
	var steamID, steam2 string
	if len(fields) >= 10 && fields[9] != "-" {
		if s2, s64, ok := steamid.Parse(fields[9]); ok {
			steam2, steamID = s2, s64
		}
	}
	return PlayerInfo{
		UserID:   userid,
		Name:     decodeHexField(fields[8]),
		Team:     team,
		TeamName: teamName,
		Alive:    alive == 1,
		Health:   health,
		Bot:      bot == 1,
		SteamID:  steamID,
		Steam2:   steam2,
	}
}

// fetchBridgeList sends "<command> <nonce>" to the game and waits for the
// bridge to finish the matching listing. A timeout of 0 uses b.timeout.
func fetchBridgeList[T any](b *commandsBridge, child *gameProcess, pending map[string]*pendingRequest[T], command, what string, timeout time.Duration) ([]T, error) {
	if child == nil {
		return nil, errNotRunning
	}
	nonce, err := newNonce()
	if err != nil {
		return nil, err
	}
	req := &pendingRequest[T]{doneChan: make(chan struct{}), items: []T{}}
	b.mu.Lock()
	pending[nonce] = req
	if timeout <= 0 {
		timeout = b.timeout
	}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(pending, nonce)
		b.mu.Unlock()
	}()
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	if err := child.write(command + " " + nonce); err != nil {
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-req.doneChan:
		b.mu.Lock()
		defer b.mu.Unlock()
		return slices.Clone(req.items), nil
	case <-timer.C:
		return nil, errors.New("timeout waiting for " + what + " list")
	case <-child.done:
		return nil, errNotRunning
	}
}

func (b *commandsBridge) fetchCommands(child *gameProcess) ([]CommandInfo, error) {
	return fetchBridgeList(b, child, b.pendingCmd, "sm_panel_commands", "command", 0)
}

func (b *commandsBridge) fetchPlayers(child *gameProcess) ([]PlayerInfo, error) {
	return b.fetchPlayersTimeout(child, 0)
}

func (b *commandsBridge) fetchPlayersTimeout(child *gameProcess, timeout time.Duration) ([]PlayerInfo, error) {
	return fetchBridgeList(b, child, b.pendingPly, "sm_panel_players", "player", timeout)
}

func (s *supervisor) invalidateCommands() {
	s.cmdMu.Lock()
	defer s.cmdMu.Unlock()
	s.commandsCached = false
	s.cachedCommands = nil
}

func (s *supervisor) getCommands(forceRefresh bool) (bool, []CommandInfo, error) {
	s.mu.Lock()
	child := s.child
	state := s.state
	s.mu.Unlock()

	if child == nil || state != "running" {
		return false, []CommandInfo{}, nil
	}

	s.cmdMu.Lock()
	if !forceRefresh && s.commandsCached {
		cached := make([]CommandInfo, len(s.cachedCommands))
		copy(cached, s.cachedCommands)
		s.cmdMu.Unlock()
		return true, cached, nil
	}
	s.cmdMu.Unlock()

	if child.commands == nil {
		child.commands = newCommandsBridge()
	}

	cmds, err := child.commands.fetchCommands(child)
	if err != nil {
		return false, []CommandInfo{}, err
	}

	s.cmdMu.Lock()
	s.cachedCommands = make([]CommandInfo, len(cmds))
	copy(s.cachedCommands, cmds)
	s.commandsCached = true
	s.cmdMu.Unlock()

	return true, cmds, nil
}

func (s *supervisor) getPlayers() ([]PlayerInfo, error) {
	return s.getPlayersTimeout(0)
}

func (s *supervisor) getPlayersTimeout(timeout time.Duration) ([]PlayerInfo, error) {
	s.mu.Lock()
	child := s.child
	state := s.state
	s.mu.Unlock()

	if child == nil || state != "running" {
		return []PlayerInfo{}, nil
	}

	if child.commands == nil {
		child.commands = newCommandsBridge()
	}

	return child.commands.fetchPlayersTimeout(child, timeout)
}

func floatPtr(v float64) *float64 { return &v }

func inferCustomCommand(name string) ([]CommandParam, bool) {
	switch strings.ToLower(name) {
	case "sm_vomitplayer":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player", Description: "Player to vomit on"},
		}, true
	case "sm_incapplayer":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player", Description: "Player to incapacitate"},
		}, true
	case "sm_speedplayer":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "speed", Type: "number", Required: false, Label: "Speed Multiplier", Default: 1.0, Min: floatPtr(0.0), Max: floatPtr(10.0), Step: floatPtr(0.1), Description: "Speed multiplier (e.g. 1.0 = normal)"},
		}, true
	case "sm_sethpplayer":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "health", Type: "number", Required: true, Label: "Health", Default: 100, Min: floatPtr(1.0), Max: floatPtr(65535.0), Step: floatPtr(1.0), Description: "Health amount"},
		}, true
	case "sm_colorplayer", "sm_colortarget":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "color", Type: "color", Required: true, Label: "Color (R G B A)", Default: "255 255 255 255", Description: "Color tint in RGBA"},
		}, true
	case "sm_setexplosion":
		return []CommandParam{
			{Name: "target", Type: "player", Required: false, Label: "Target Player", Description: "Spawn explosion at target player or aim"},
		}, true
	case "sm_sizeplayer", "sm_sizetarget":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "scale", Type: "number", Required: true, Label: "Scale", Default: 1.0, Min: floatPtr(0.1), Max: floatPtr(10.0), Step: floatPtr(0.1), Description: "Size scale multiplier"},
		}, true
	case "sm_dontrush":
		return []CommandParam{
			{Name: "enabled", Type: "enum", Required: false, Label: "State", Options: []string{"0", "1"}, Default: "1", Description: "Toggle don't rush (0/1)"},
		}, true
	case "sm_changehp":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "amount", Type: "number", Required: true, Label: "Health Change", Default: 10, Step: floatPtr(1.0), Description: "Amount of health to add or subtract"},
		}, true
	case "sm_airstrike":
		return []CommandParam{
			{Name: "target", Type: "player", Required: false, Label: "Target Player", Description: "Target for airstrike"},
		}, true
	case "sm_gnomerain":
		return []CommandParam{
			{Name: "target", Type: "player", Required: false, Label: "Target Player"},
			{Name: "count", Type: "number", Required: false, Label: "Count", Default: 10, Min: floatPtr(1.0), Max: floatPtr(100.0), Step: floatPtr(1.0), Description: "Number of gnomes"},
		}, true
	case "sm_gnomewipe":
		return []CommandParam{}, true
	case "sm_godmode":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "enabled", Type: "enum", Required: false, Label: "State", Options: []string{"0", "1"}, Default: "1", Description: "1 to enable, 0 to disable"},
		}, true
	case "sm_l4drain":
		return []CommandParam{
			{Name: "target", Type: "player", Required: false, Label: "Target Player"},
		}, true
	case "sm_shakeplayer", "sm_shake":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "intensity", Type: "number", Required: false, Label: "Intensity", Default: 10, Min: floatPtr(1.0), Max: floatPtr(50.0), Step: floatPtr(1.0), Description: "Shake intensity"},
		}, true
	case "sm_charge":
		return []CommandParam{
			{Name: "target", Type: "player", Required: false, Label: "Target Player"},
		}, true
	case "sm_weaponrain":
		return []CommandParam{
			{Name: "target", Type: "player", Required: false, Label: "Target Player"},
			{Name: "weapon", Type: "text", Required: false, Label: "Weapon Class", Description: "Weapon entity classname"},
		}, true
	case "sm_bleedplayer":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
		}, true
	case "sm_ignite":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "duration", Type: "number", Required: false, Label: "Duration (seconds)", Default: 10, Min: floatPtr(1.0), Max: floatPtr(120.0), Step: floatPtr(1.0), Description: "Ignite duration"},
		}, true
	case "sm_teleport":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "destination", Type: "player", Required: false, Label: "Destination Player", Description: "Player to teleport target to"},
		}, true
	case "sm_acidspill":
		return []CommandParam{
			{Name: "target", Type: "player", Required: false, Label: "Target Player"},
		}, true
	case "sm_adren":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "duration", Type: "number", Required: false, Label: "Duration (seconds)", Default: 15, Min: floatPtr(1.0), Max: floatPtr(120.0), Step: floatPtr(1.0), Description: "Adrenaline duration"},
		}, true
	case "sm_temphp":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "amount", Type: "number", Required: true, Label: "Temp Health", Default: 100, Min: floatPtr(1.0), Max: floatPtr(1000.0), Step: floatPtr(1.0), Description: "Temporary health buffer"},
		}, true
	case "sm_revive":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
		}, true
	case "sm_oldmovie":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
		}, true
	case "sm_shove":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
		}, true
	case "sm_respawn", "sm_respawnex":
		return []CommandParam{
			{Name: "target", Type: "player_multi", Required: true, Label: "Target Player(s)", Description: "Players to respawn"},
		}, true
	case "sm_slap":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "damage", Type: "number", Required: false, Label: "Damage", Default: 0, Min: floatPtr(0.0), Max: floatPtr(100.0), Step: floatPtr(1.0), Description: "Damage to inflict"},
		}, true
	case "sm_slay":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
		}, true
	case "sm_kick":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "reason", Type: "text", Required: false, Label: "Reason", Description: "Reason for kick"},
		}, true
	case "sm_ban":
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
			{Name: "minutes", Type: "number", Required: true, Label: "Minutes", Default: 0, Min: floatPtr(0.0), Step: floatPtr(1.0), Description: "0 for permanent ban"},
			{Name: "reason", Type: "text", Required: false, Label: "Reason", Description: "Reason for ban"},
		}, true
	case "sm_cvar":
		return []CommandParam{
			{Name: "cvar", Type: "text", Required: true, Label: "ConVar Name", Description: "ConVar name"},
			{Name: "value", Type: "text", Required: false, Label: "New Value", Description: "New value"},
		}, true
	}
	return nil, false
}

var tokenRegex = regexp.MustCompile(`(<[^>]+>|\[[^\]]+\])`)

func parseDescriptionTokens(desc string) []CommandParam {
	matches := tokenRegex.FindAllString(desc, -1)
	if len(matches) == 0 {
		return nil
	}

	var params []CommandParam
	seenTarget := false
	seenColor := false

	for i := 0; i < len(matches); i++ {
		token := matches[i]
		required := strings.HasPrefix(token, "<")
		inner := strings.Trim(token, "<>[]")
		lower := strings.ToLower(strings.TrimSpace(inner))

		// Check for multi-token color pattern: <R> <G> <B> [A]
		if (lower == "r" || lower == "red") && i+2 < len(matches) {
			next1 := strings.ToLower(strings.Trim(matches[i+1], "<>[]"))
			next2 := strings.ToLower(strings.Trim(matches[i+2], "<>[]"))
			if (next1 == "g" || next1 == "green") && (next2 == "b" || next2 == "blue") {
				i += 2
				if i+1 < len(matches) {
					next3 := strings.ToLower(strings.Trim(matches[i+1], "<>[]"))
					if next3 == "a" || next3 == "alpha" {
						i++
					}
				}
				params = append(params, CommandParam{
					Name:        "color",
					Type:        "color",
					Required:    required,
					Label:       "Color (R G B A)",
					Default:     "255 255 255 255",
					Description: "Color components",
				})
				seenColor = true
				continue
			}
		}

		// Color
		if lower == "r g b a" || lower == "rgba" || lower == "color" || lower == "r g b [a]" || lower == "r g b" {
			if !seenColor {
				params = append(params, CommandParam{
					Name:        "color",
					Type:        "color",
					Required:    required,
					Label:       "Color (R G B A)",
					Default:     "255 255 255 255",
					Description: "Color tint in RGBA",
				})
				seenColor = true
			}
			continue
		}

		// Target / Player
		if lower == "#userid|name" || lower == "target" || lower == "targets" || lower == "player" || lower == "client" || lower == "user" || strings.HasPrefix(lower, "player1") || lower == "#userid" || lower == "user/group" {
			if !seenTarget {
				isMulti := strings.Contains(lower, "player1") || lower == "targets" || strings.Contains(desc, "...")
				paramType := "player"
				label := "Target Player"
				if isMulti {
					paramType = "player_multi"
					label = "Target Player(s)"
				}
				params = append(params, CommandParam{
					Name:        "target",
					Type:        paramType,
					Required:    required,
					Label:       label,
					Description: "Target player or pattern",
				})
				seenTarget = true
			}
			continue
		}

		// Skip follow-up player tokens when multi-player pattern like [player2] ... [playerN] is present
		if seenTarget && (strings.HasPrefix(lower, "player") || lower == "... [playern]") {
			continue
		}

		// Enum / Toggle
		if lower == "0/1" || lower == "1/0" || lower == "0|1" || lower == "1|0" || lower == "on/off" {
			params = append(params, CommandParam{
				Name:        "enabled",
				Type:        "enum",
				Required:    required,
				Label:       "State",
				Options:     []string{"0", "1"},
				Default:     "1",
				Description: "Toggle state (0/1)",
			})
			continue
		}

		// Numeric tokens
		if lower == "amount" || lower == "value" || lower == "damage" || lower == "time" || lower == "seconds" || lower == "duration" || lower == "minutes|0" || lower == "minutes" || lower == "count" || lower == "health" || lower == "hp" || lower == "speed" || lower == "scale" || lower == "size" {
			// Check if previous was cvar; if so, value is text, not number
			if (lower == "value" || lower == "new value") && len(params) > 0 && params[len(params)-1].Name == "cvar" {
				params = append(params, CommandParam{
					Name:        "value",
					Type:        "text",
					Required:    required,
					Label:       "Value",
					Description: "New ConVar value",
				})
				continue
			}

			paramName := lower
			if strings.Contains(paramName, "|") {
				paramName = strings.Split(paramName, "|")[0]
			}
			label := titleCase(paramName)
			if lower == "minutes|0" {
				label = "Minutes"
			}
			params = append(params, CommandParam{
				Name:        paramName,
				Type:        "number",
				Required:    required,
				Label:       label,
				Description: label + " parameter",
			})
			continue
		}

		// ConVar
		if lower == "cvar" {
			params = append(params, CommandParam{
				Name:        "cvar",
				Type:        "text",
				Required:    required,
				Label:       "ConVar Name",
				Description: "Target ConVar name",
			})
			continue
		}

		// Fallback text parameter
		paramName := lower
		if strings.Contains(paramName, " ") {
			paramName = strings.ReplaceAll(paramName, " ", "_")
		}
		params = append(params, CommandParam{
			Name:        paramName,
			Type:        "text",
			Required:    required,
			Label:       titleCase(inner),
			Description: inner,
		})
	}

	return params
}

func titleCase(s string) string {
	if s == "" {
		return ""
	}
	parts := strings.Fields(strings.ReplaceAll(s, "_", " "))
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + strings.ToLower(p[1:])
		}
	}
	return strings.Join(parts, " ")
}

func inferCommandParams(name, desc string) []CommandParam {
	if params, ok := inferCustomCommand(name); ok {
		return params
	}
	if parsed := parseDescriptionTokens(desc); len(parsed) > 0 {
		return parsed
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, "player") || strings.HasSuffix(lower, "target") {
		return []CommandParam{
			{Name: "target", Type: "player", Required: true, Label: "Target Player"},
		}
	}
	return []CommandParam{}
}

func categorizeCommand(name, desc string) string {
	combined := strings.ToLower(name + " " + desc)
	for _, kw := range []string{"hp", "health", "slay", "slap", "kick", "ban", "mute", "gag", "silence", "teleport", "tp", "bring", "goto", "revive", "respawn", "give", "weapon", "ammo", "freeze", "burn", "drug", "blind", "beacon", "team", "swap", "spec"} {
		if strings.Contains(combined, kw) {
			return "Player Actions"
		}
	}
	for _, kw := range []string{"fun", "god", "noclip", "gravity", "speed", "color", "glow", "size", "scale", "spawn", "witch", "tank", "hunter", "smoker", "boomer", "charger", "spitter", "jockey", "zombie", "horde", "panic", "fire", "explode", "rocket", "timebomb", "firebomb", "vomit", "airstrike", "rain", "shake"} {
		if strings.Contains(combined, kw) {
			return "Fun & Combat"
		}
	}
	for _, kw := range []string{"admin", "map", "changelevel", "cvar", "rcon", "exec", "unban", "who", "plugins", "reload", "restart", "quit", "say", "csay", "hsay", "msay", "tsay", "vote", "cancelvote"} {
		if strings.Contains(combined, kw) {
			return "Server Admin"
		}
	}
	return "Plugins"
}
