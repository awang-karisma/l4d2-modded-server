package panel

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	rconResponseVal  int32 = 0
	rconExecCommand  int32 = 2
	rconAuthResponse int32 = 2
	rconAuth         int32 = 3
)

var (
	reHostname  = regexp.MustCompile(`hostname:\s*(.+)`)
	reMap       = regexp.MustCompile(`map\s*:\s*([^\s]+)`)
	rePlayers   = regexp.MustCompile(`players\s*:\s*(\d+)\s+humans?,\s*(\d+)\s+bots?\s*\((\d+)\s+max\)`)
	reVersion   = regexp.MustCompile(`(?m)^version\s*:\s*(.+)$`)
	reConnected = regexp.MustCompile(`^\d+:\d+(?::\d+)?$`)
)

type queryInfo struct {
	Map                 string  `json:"map"`
	Players             int     `json:"players"`
	Humans              int     `json:"humans"`
	Bots                int     `json:"bots"`
	MaxPlayers          int     `json:"max_players"`
	ServerName          string  `json:"server_name"`
	Version             string  `json:"version,omitempty"`
	Reachable           bool    `json:"query_reachable"`
	StatsAvailable      bool    `json:"stats_available"`
	CPUPercent          float64 `json:"cpu_percent"`
	NetInKBps           float64 `json:"net_in_kbps"`
	NetOutKBps          float64 `json:"net_out_kbps"`
	FPS                 float64 `json:"fps"`
	MapChanges          int     `json:"map_changes"`
	Connects            int     `json:"connects"`
	EngineUptimeMinutes int     `json:"engine_uptime_minutes"`
}

func writeRCONPacket(w io.Writer, id, packetType int32, body string) error {
	size := int32(10 + len(body))
	buf := make([]byte, 4+size)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(size))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(id))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(packetType))
	copy(buf[12:], body)
	buf[len(buf)-2] = 0
	buf[len(buf)-1] = 0
	_, err := w.Write(buf)
	return err
}

func readRCONPacket(r io.Reader) (id, packetType int32, body string, err error) {
	var sizeBuf [4]byte
	if _, err := io.ReadFull(r, sizeBuf[:]); err != nil {
		return 0, 0, "", err
	}
	size := int32(binary.LittleEndian.Uint32(sizeBuf[:]))
	if size < 10 || size > 65536 {
		return 0, 0, "", errors.New("invalid rcon packet size")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, 0, "", err
	}
	id = int32(binary.LittleEndian.Uint32(data[0:4]))
	packetType = int32(binary.LittleEndian.Uint32(data[4:8]))
	bodyBytes := data[8:]
	if idx := bytes.IndexByte(bodyBytes, 0); idx >= 0 {
		body = string(bodyBytes[:idx])
	} else {
		body = string(bodyBytes)
	}
	return id, packetType, body, nil
}

func collapseASCIISpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func isAlphaState(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func parseStatusPlayerLine(line string) (PlayerInfo, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "#") {
		return PlayerInfo{}, false
	}
	rest := strings.TrimSpace(trimmed[1:])
	if rest == "" {
		return PlayerInfo{}, false
	}
	firstQuote := strings.IndexByte(rest, '"')
	lastQuote := strings.LastIndexByte(rest, '"')
	if firstQuote < 0 || lastQuote <= firstQuote {
		return PlayerInfo{}, false
	}
	preFields := strings.Fields(rest[:firstQuote])
	if len(preFields) == 0 {
		return PlayerInfo{}, false
	}
	userid, err := strconv.Atoi(preFields[0])
	if err != nil {
		return PlayerInfo{}, false
	}
	name := rest[firstQuote+1 : lastQuote]
	after := strings.Fields(rest[lastQuote+1:])
	if len(after) == 0 {
		return PlayerInfo{}, false
	}
	p := PlayerInfo{
		UserID: userid,
		Name:   name,
	}
	uniqueID := after[0]
	if uniqueID == "BOT" {
		p.Bot = true
		for _, tok := range after[1:] {
			if isAlphaState(tok) {
				p.State = tok
				break
			}
		}
		return p, true
	}
	if s2, s64, ok := parseSteamIdentity(uniqueID); ok {
		p.Steam2 = s2
		p.SteamID = s64
	}
	restTokens := after[1:]
	pingLossDone := false
	for i := 0; i < len(restTokens); i++ {
		tok := restTokens[i]
		if p.Connected == "" && reConnected.MatchString(tok) {
			p.Connected = tok
			continue
		}
		if !pingLossDone && i+1 < len(restTokens) {
			if ping, err1 := strconv.Atoi(tok); err1 == nil {
				if loss, err2 := strconv.Atoi(restTokens[i+1]); err2 == nil {
					p.Ping = ping
					p.Loss = loss
					pingLossDone = true
					i++
					continue
				}
			}
		}
		if p.State == "" && isAlphaState(tok) {
			p.State = tok
		}
	}
	return p, true
}

func parseStatusFull(output string) (queryInfo, []PlayerInfo) {
	var info queryInfo
	if m := reHostname.FindStringSubmatch(output); len(m) > 1 {
		info.ServerName = strings.TrimRight(m[1], "\r\n")
	}
	if m := reMap.FindStringSubmatch(output); len(m) > 1 {
		info.Map = m[1]
	}
	if m := rePlayers.FindStringSubmatch(output); len(m) > 3 {
		humans, _ := strconv.Atoi(m[1])
		bots, _ := strconv.Atoi(m[2])
		maxPlayers, _ := strconv.Atoi(m[3])
		info.Humans = humans
		info.Bots = bots
		info.Players = humans + bots
		info.MaxPlayers = maxPlayers
	}
	if m := reVersion.FindStringSubmatch(output); len(m) > 1 {
		info.Version = collapseASCIISpaces(strings.TrimSpace(m[1]))
	}
	if info.ServerName != "" && info.Map != "" {
		info.Reachable = true
	}
	var players []PlayerInfo
	for _, line := range strings.Split(output, "\n") {
		if p, ok := parseStatusPlayerLine(line); ok {
			players = append(players, p)
		}
	}
	return info, players
}

func parseStatus(output string) queryInfo {
	info, _ := parseStatusFull(output)
	return info
}

func parseRCONStats(output string, info *queryInfo) bool {
	if info == nil {
		return false
	}
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		upper := strings.ToUpper(line)
		if !strings.Contains(upper, "CPU") || !strings.Contains(upper, "FPS") || !strings.Contains(upper, "CONNECTS") {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			row := strings.TrimSpace(lines[j])
			if row == "" {
				continue
			}
			fields := strings.Fields(row)
			if len(fields) < 8 {
				return false
			}
			cpu, err0 := strconv.ParseFloat(fields[0], 64)
			netIn, err1 := strconv.ParseFloat(fields[1], 64)
			netOut, err2 := strconv.ParseFloat(fields[2], 64)
			uptime, err3 := strconv.Atoi(fields[3])
			mapChanges, err4 := strconv.Atoi(fields[4])
			fps, err5 := strconv.ParseFloat(fields[5], 64)
			_, err6 := strconv.Atoi(fields[6])
			connects, err7 := strconv.Atoi(fields[7])
			if err0 != nil || err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil || err7 != nil {
				return false
			}
			info.CPUPercent = cpu
			info.NetInKBps = netIn
			info.NetOutKBps = netOut
			info.EngineUptimeMinutes = uptime
			info.MapChanges = mapChanges
			info.FPS = fps
			info.Connects = connects
			info.StatsAvailable = true
			return true
		}
		return false
	}
	return false
}

func queryRCONFull(ctx context.Context, target, rconPassword string) (queryInfo, []PlayerInfo) {
	if rconPassword == "" {
		return queryInfo{}, nil
	}
	dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		return queryInfo{}, nil
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))

	if err := writeRCONPacket(conn, 1, rconAuth, rconPassword); err != nil {
		return queryInfo{}, nil
	}
	for {
		respID, respType, _, err := readRCONPacket(conn)
		if err != nil {
			return queryInfo{}, nil
		}
		if respType == rconResponseVal {
			continue
		}
		if respType == rconAuthResponse {
			if respID == -1 {
				return queryInfo{}, nil
			}
			break
		}
		return queryInfo{}, nil
	}

	if err := writeRCONPacket(conn, 2, rconExecCommand, "status"); err != nil {
		return queryInfo{}, nil
	}
	_, respType, body, err := readRCONPacket(conn)
	if err != nil || respType != rconResponseVal {
		return queryInfo{}, nil
	}
	info, players := parseStatusFull(body)
	if info.Reachable {
		_ = conn.SetDeadline(time.Now().Add(350 * time.Millisecond))
		if err := writeRCONPacket(conn, 3, rconExecCommand, "stats"); err == nil {
			for {
				respID, respType, statsBody, err := readRCONPacket(conn)
				if err != nil {
					break
				}
				if respID != 3 {
					continue
				}
				if respType == rconResponseVal {
					parseRCONStats(statsBody, &info)
				}
				break
			}
		}
	}
	return info, players
}

func queryRCON(ctx context.Context, target, rconPassword string) queryInfo {
	info, _ := queryRCONFull(ctx, target, rconPassword)
	return info
}

func (s *supervisor) pollQuery(ctx context.Context, target string) {
	if target == "" {
		target = "127.0.0.1:" + s.launch.port
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		status, child := s.status()
		if child != nil && status.State == "running" {
			info, players := queryRCONFull(ctx, target, s.rconPassword)
			s.mu.Lock()
			if s.child == child && s.state == "running" {
				s.query = info
				s.rconPlayers = players
				s.broadcastStatusLocked()
			}
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
