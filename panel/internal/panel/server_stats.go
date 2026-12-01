package panel

import (
	"context"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

type serverRuntimeConfig struct {
	Difficulty string `json:"difficulty,omitempty"`
	GameTypes  string `json:"gametypes,omitempty"`
	Bridge     string `json:"bridge"`
}

type serverModsSummary struct {
	Available      bool `json:"available"`
	EnabledAddons  int  `json:"enabled_addons"`
	TotalAddons    int  `json:"total_addons"`
	EnabledPlugins int  `json:"enabled_plugins"`
	TotalPlugins   int  `json:"total_plugins"`
}

type serverStatsResponse struct {
	Status           gameStatus          `json:"status"`
	Players          []PlayerInfo        `json:"players"`
	PlayersAvailable bool                `json:"players_available"`
	PlayersSource    string              `json:"players_source"`
	Totals           serverTotals        `json:"totals"`
	Config           serverRuntimeConfig `json:"config"`
	Mods             serverModsSummary   `json:"mods"`
}

func enrichPlayersFromRCON(players, rconPlayers []PlayerInfo) {
	if len(players) == 0 || len(rconPlayers) == 0 {
		return
	}
	byUserID := make(map[int]PlayerInfo, len(rconPlayers))
	bySteam2 := make(map[string]PlayerInfo, len(rconPlayers))
	botByName := make(map[string]PlayerInfo)
	botNameCount := make(map[string]int)
	for _, rp := range rconPlayers {
		if rp.UserID > 0 {
			byUserID[rp.UserID] = rp
		}
		if rp.Steam2 != "" {
			bySteam2[rp.Steam2] = rp
		}
		if rp.Bot && rp.Name != "" {
			botNameCount[rp.Name]++
			botByName[rp.Name] = rp
		}
	}
	for i := range players {
		var match PlayerInfo
		var ok bool
		if players[i].UserID > 0 {
			match, ok = byUserID[players[i].UserID]
		}
		if !ok && players[i].Steam2 != "" {
			match, ok = bySteam2[players[i].Steam2]
		}
		if !ok && players[i].Bot && players[i].Name != "" && botNameCount[players[i].Name] == 1 {
			match, ok = botByName[players[i].Name]
		}
		if ok {
			players[i].Ping = match.Ping
			players[i].Loss = match.Loss
			players[i].Connected = match.Connected
			players[i].State = match.State
		}
	}
}

func playerTeamOrder(team int) int {
	switch team {
	case 2:
		return 0
	case 3:
		return 1
	case 1:
		return 2
	default:
		return 3
	}
}

func sortPlayers(players []PlayerInfo) {
	sort.Slice(players, func(i, j int) bool {
		if players[i].Bot != players[j].Bot {
			return !players[i].Bot
		}
		ti, tj := playerTeamOrder(players[i].Team), playerTeamOrder(players[j].Team)
		if ti != tj {
			return ti < tj
		}
		if players[i].UserID != players[j].UserID {
			return players[i].UserID < players[j].UserID
		}
		return players[i].Name < players[j].Name
	})
}

func (p *panel) serverStats(w http.ResponseWriter, r *http.Request) {
	var status gameStatus
	if p.game != nil {
		status, _ = p.game.status()
	}

	players := []PlayerInfo{}
	playersAvailable := false
	playersSource := "none"

	if status.State == "running" && p.game != nil {
		rconPlayers := p.game.rconPlayersSnapshot()
		var bridgePlayers []PlayerInfo
		var bridgeErr error
		bridgeTried := false
		if !strings.EqualFold(os.Getenv("INSTALL_SOURCEMOD"), "false") {
			bridgeTried = true
			bridgePlayers, bridgeErr = p.game.getPlayersTimeout(1000 * time.Millisecond)
		}
		if bridgeTried && bridgeErr == nil && (len(bridgePlayers) > 0 || len(rconPlayers) == 0) {
			players = append(players, bridgePlayers...)
			enrichPlayersFromRCON(players, rconPlayers)
			playersAvailable = true
			playersSource = "bridge"
		} else if len(rconPlayers) > 0 {
			players = append(players, rconPlayers...)
			playersAvailable = true
			playersSource = "rcon"
		} else if status.Reachable && status.Players == 0 {
			playersAvailable = true
			playersSource = "rcon"
		}
		sortPlayers(players)
	}

	totals := serverTotals{Available: false}
	if p.stats != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		t, err := p.stats.serverTotals(ctx)
		cancel()
		if err == nil {
			totals = t
		}
	}

	bridge, _, live := p.bridgeStatus()
	var values map[string]string
	if p.stats != nil && p.stats.db != nil {
		values, _ = configValues(p.stats.db)
	}
	difficulty := live["z_difficulty"]
	if difficulty == "" {
		difficulty = values["z_difficulty"]
	}
	if difficulty == "" {
		difficulty = os.Getenv("Z_DIFFICULTY")
	}
	gameTypes := live["sv_gametypes"]
	if gameTypes == "" {
		gameTypes = values["sv_gametypes"]
	}
	if gameTypes == "" {
		gameTypes = os.Getenv("GAMEMODE")
	}
	if gameTypes == "" {
		gameTypes = os.Getenv("SV_GAMETYPES")
	}

	var mods serverModsSummary
	if p.gameDir != "" && p.modsDir != "" {
		if items, err := listMods(p.gameDir, p.modsDir, modSpecs[:]); err == nil {
			mods.Available = true
			for _, item := range items {
				switch item.Kind {
				case "vpk":
					mods.TotalAddons++
					if item.Enabled {
						mods.EnabledAddons++
					}
				case "smx":
					mods.TotalPlugins++
					if item.Enabled {
						mods.EnabledPlugins++
					}
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, serverStatsResponse{
		Status:           status,
		Players:          players,
		PlayersAvailable: playersAvailable,
		PlayersSource:    playersSource,
		Totals:           totals,
		Config: serverRuntimeConfig{
			Difficulty: difficulty,
			GameTypes:  gameTypes,
			Bridge:     bridge,
		},
		Mods: mods,
	})
}
